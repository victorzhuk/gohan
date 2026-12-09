package gohan

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func titleLog() *stores.MemorySessionLog {
	return stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
}

func sessionMeta(t *testing.T, log *stores.MemorySessionLog, sid string) stores.SessionMeta {
	t.Helper()
	ctx := principalCtx(context.Background())
	owner, err := log.Owner(ctx, sid)
	if err != nil {
		t.Fatalf("owner %s: %v", sid, err)
	}
	metas, _, err := log.Sessions(ctx, owner, stores.SessionQuery{Kinds: []stores.SessionKind{stores.SessionPrimary, stores.SessionFork}})
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	for _, m := range metas {
		if m.ID == sid {
			return m
		}
	}
	t.Fatalf("session %s not indexed", sid)
	return stores.SessionMeta{}
}

// titleGen is the conversation-level TitleFunc injection the tests use: it
// answers "Title N" per call.
func titleGen(calls *atomic.Int32) TitleFunc {
	return func(context.Context, []types.Block) (string, error) {
		n := calls.Add(1)
		return fmt.Sprintf("Title %d", n), nil
	}
}

func titleRun(t *testing.T, log *stores.MemorySessionLog, conv *conversation, sid, want string) {
	t.Helper()
	conv.maybeTitle(principalCtx(context.Background()), sid)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if sessionMeta(t, log, sid).Title == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("title = %q, want %q", sessionMeta(t, log, sid).Title, want)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSessionTitleOnce(t *testing.T) {
	t.Run("flow.title-generated-after-first-done", func(t *testing.T) {
		log := titleLog()
		conv := &conversation{log: log}
		var calls atomic.Int32
		conv.titleGenerate = titleGen(&calls)
		ctx := principalCtx(context.Background())
		if _, err := log.Append(ctx, "s1", 0, userMsg("hello there")); err != nil {
			t.Fatalf("append: %v", err)
		}
		titleRun(t, log, conv, "s1", "Title 1")
		meta := sessionMeta(t, log, "s1")
		if !meta.TitleLocked {
			t.Fatalf("generated title left TitleLocked = false, want the write to lock it")
		}
		if pending, err := conv.titlePending(ctx, "s1"); err != nil || pending {
			t.Fatalf("titlePending after a title = (%v, %v), want false", pending, err)
		}
		conv.maybeTitle(ctx, "s1")
		time.Sleep(20 * time.Millisecond)
		if calls.Load() != 1 {
			t.Fatalf("title generator called %d times, want the one run", calls.Load())
		}
		if got := sessionMeta(t, log, "s1").Title; got != "Title 1" {
			t.Fatalf("title = %q, want the first title kept", got)
		}
	})

	t.Run("flow.title-locked-by-rename", func(t *testing.T) {
		log := titleLog()
		conv := &conversation{log: log}
		var calls atomic.Int32
		conv.titleGenerate = titleGen(&calls)
		ctx := principalCtx(context.Background())
		if _, err := log.Append(ctx, "s1", 0, userMsg("hello there")); err != nil {
			t.Fatalf("append: %v", err)
		}
		renamed := "My Own Name"
		if err := log.UpdateSession(ctx, "s1", stores.SessionPatch{Title: &renamed}); err != nil {
			t.Fatalf("rename: %v", err)
		}
		if pending, err := conv.titlePending(ctx, "s1"); err != nil || pending {
			t.Fatalf("titlePending after a rename = (%v, %v), want false", pending, err)
		}
		conv.maybeTitle(ctx, "s1")
		time.Sleep(20 * time.Millisecond)
		if calls.Load() != 0 {
			t.Fatalf("title generator called %d times after a rename, want 0", calls.Load())
		}
		if got := sessionMeta(t, log, "s1").Title; got != renamed {
			t.Fatalf("title = %q, want the user's rename", got)
		}
	})

	t.Run("flow.title-locked-by-rename/concurrent-rename", func(t *testing.T) {
		log := titleLog()
		conv := &conversation{log: log}
		var calls atomic.Int32
		generated := make(chan struct{})
		release := make(chan struct{})
		conv.titleGenerate = func(context.Context, []types.Block) (string, error) {
			calls.Add(1)
			close(generated)
			<-release
			return "Slow Title", nil
		}
		ctx := principalCtx(context.Background())
		if _, err := log.Append(ctx, "s1", 0, userMsg("hello there")); err != nil {
			t.Fatalf("append: %v", err)
		}
		conv.maybeTitle(ctx, "s1")
		<-generated
		renamed := "My Own Name"
		if err := log.UpdateSession(ctx, "s1", stores.SessionPatch{Title: &renamed}); err != nil {
			t.Fatalf("rename: %v", err)
		}
		close(release)
		// The conditional generated write refuses: the rename stays and the
		// claim is still released.
		waitFor(t, "claim released after a refused write", func() bool {
			conv.titleMu.Lock()
			defer conv.titleMu.Unlock()
			return len(conv.titled) == 0
		})
		meta := sessionMeta(t, log, "s1")
		if meta.Title != renamed {
			t.Fatalf("title = %q, want the user's rename kept", meta.Title)
		}
		if !meta.TitleLocked {
			t.Fatal("rename left TitleLocked = false, want the rename to lock the title")
		}
		if calls.Load() != 1 {
			t.Fatalf("title generator called %d times, want one generation", calls.Load())
		}
		conv.maybeTitle(ctx, "s1")
		time.Sleep(20 * time.Millisecond)
		if calls.Load() != 1 {
			t.Fatalf("title generator called %d times after the rename, want no second generation", calls.Load())
		}
		if got := sessionMeta(t, log, "s1").Title; got != renamed {
			t.Fatalf("title = %q, want the user's rename kept", got)
		}
	})

	t.Run("claim-is-atomic-under-concurrent-triggers", func(t *testing.T) {
		log := titleLog()
		conv := &conversation{log: log}
		var calls atomic.Int32
		release := make(chan struct{})
		conv.titleGenerate = func(context.Context, []types.Block) (string, error) {
			calls.Add(1)
			<-release
			return "Slow Title", nil
		}
		ctx := principalCtx(context.Background())
		if _, err := log.Append(ctx, "s1", 0, userMsg("hello there")); err != nil {
			t.Fatalf("append: %v", err)
		}
		var wg sync.WaitGroup
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				conv.maybeTitle(ctx, "s1")
			}()
		}
		wg.Wait()
		close(release)
		titleRun(t, log, conv, "s1", "Slow Title")
		if calls.Load() != 1 {
			t.Fatalf("title generator called %d times, want one claim to win", calls.Load())
		}
	})

	t.Run("missing-hook-starts-no-child-run", func(t *testing.T) {
		log := titleLog()
		conv := &conversation{log: log}
		ctx := principalCtx(context.Background())
		if _, err := log.Append(ctx, "s1", 0, userMsg("hello there")); err != nil {
			t.Fatalf("append: %v", err)
		}
		conv.maybeTitle(ctx, "s1")
		time.Sleep(20 * time.Millisecond)
		owner, err := log.Owner(ctx, "s1")
		if err != nil {
			t.Fatalf("owner: %v", err)
		}
		kids, _, err := log.Sessions(ctx, owner, stores.SessionQuery{Kinds: []stores.SessionKind{stores.SessionChild}})
		if err != nil {
			t.Fatalf("sessions: %v", err)
		}
		if len(kids) != 0 {
			t.Fatalf("child sessions = %v, want none without a hook", kids)
		}
		if got := sessionMeta(t, log, "s1").Title; got != "" {
			t.Fatalf("title = %q, want none without a hook", got)
		}
	})
}

// flakyTitleLog fails the generated-title write while armed, so a title
// generation observes the store error the claim must survive.
type flakyTitleLog struct {
	*stores.MemorySessionLog
	fail atomic.Bool
}

var errGeneratedTitleFailed = errors.New("generated title write unavailable")

func (l *flakyTitleLog) SetGeneratedTitle(ctx context.Context, sessionID, title string) (bool, error) {
	if l.fail.Load() {
		return false, errGeneratedTitleFailed
	}
	return l.MemorySessionLog.SetGeneratedTitle(ctx, sessionID, title)
}

// TestTitleClaimReleased proves flow.title-claim-released: the session's
// claim entry is released on completion, generation failure and generated
// write failure, and a later run of the same session may attempt the title
// again.
func TestTitleClaimReleased(t *testing.T) {
	t.Run("flow.title-claim-released", func(t *testing.T) {
		log := titleLog()
		conv := &conversation{log: log}
		var calls atomic.Int32
		conv.titleGenerate = titleGen(&calls)
		ctx := principalCtx(context.Background())
		for _, sid := range []string{"s1", "s2"} {
			if _, err := log.Append(ctx, sid, 0, userMsg("hello there")); err != nil {
				t.Fatalf("append %s: %v", sid, err)
			}
		}
		titleRun(t, log, conv, "s1", "Title 1")
		titleRun(t, log, conv, "s2", "Title 2")
		waitFor(t, "claims released after completion", func() bool {
			conv.titleMu.Lock()
			defer conv.titleMu.Unlock()
			return len(conv.titled) == 0
		})
	})

	t.Run("flow.title-claim-released/failure-releases", func(t *testing.T) {
		log := titleLog()
		conv := &conversation{log: log}
		var calls atomic.Int32
		conv.titleGenerate = func(context.Context, []types.Block) (string, error) {
			calls.Add(1)
			return "", errors.New("generator down")
		}
		ctx := principalCtx(context.Background())
		if _, err := log.Append(ctx, "s1", 0, userMsg("hello there")); err != nil {
			t.Fatalf("append: %v", err)
		}
		conv.maybeTitle(ctx, "s1")
		waitFor(t, "claim released after a failed generation", func() bool {
			conv.titleMu.Lock()
			defer conv.titleMu.Unlock()
			return len(conv.titled) == 0
		})
		if got := sessionMeta(t, log, "s1").Title; got != "" {
			t.Fatalf("title = %q, want none after a failed generation", got)
		}

		// A later run of the same session may attempt the title again.
		conv.titleGenerate = titleGen(&calls)
		titleRun(t, log, conv, "s1", "Title 2")
		if calls.Load() != 2 {
			t.Fatalf("title generator called %d times, want the retry", calls.Load())
		}
	})

	t.Run("flow.title-claim-released/write-failure-releases", func(t *testing.T) {
		log := &flakyTitleLog{MemorySessionLog: titleLog()}
		log.fail.Store(true)
		conv := &conversation{log: log}
		var calls atomic.Int32
		conv.titleGenerate = titleGen(&calls)
		ctx := principalCtx(context.Background())
		if _, err := log.Append(ctx, "s1", 0, userMsg("hello there")); err != nil {
			t.Fatalf("append: %v", err)
		}
		conv.maybeTitle(ctx, "s1")
		waitFor(t, "claim released after a failed write", func() bool {
			conv.titleMu.Lock()
			defer conv.titleMu.Unlock()
			return len(conv.titled) == 0
		})
		if got := sessionMeta(t, log.MemorySessionLog, "s1").Title; got != "" {
			t.Fatalf("title = %q, want none after a failed write", got)
		}

		log.fail.Store(false)
		titleRun(t, log.MemorySessionLog, conv, "s1", "Title 2")
		if calls.Load() != 2 {
			t.Fatalf("title generator called %d times, want the retry", calls.Load())
		}
	})
}

func TestSessionTitleFork(t *testing.T) {
	log := titleLog()
	conv := &conversation{log: log}
	var calls atomic.Int32
	conv.titleGenerate = titleGen(&calls)
	ctx := principalCtx(context.Background())
	if _, err := log.Append(ctx, "parent", 0, userMsg("hello there")); err != nil {
		t.Fatalf("append: %v", err)
	}
	parentTitle := "Quarterly Refund Questions"
	if err := log.UpdateSession(ctx, "parent", stores.SessionPatch{Title: &parentTitle}); err != nil {
		t.Fatalf("title parent: %v", err)
	}
	h, err := log.Load(ctx, "parent")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	forker, ok := any(log).(stores.SessionForker)
	if !ok {
		t.Fatal("session log does not satisfy SessionForker")
	}
	child, err := forker.Fork(ctx, "parent", h.Messages[0].ID)
	if err != nil {
		t.Fatalf("fork: %v", err)
	}
	want := parentTitle + " (edited)"
	meta := sessionMeta(t, log, child)
	if meta.Kind != stores.SessionFork {
		t.Fatalf("fork kind = %v, want SessionFork", meta.Kind)
	}
	if meta.Title != want {
		t.Fatalf("fork title = %q, want %q", meta.Title, want)
	}
	if pending, err := conv.titlePending(ctx, child); err != nil || pending {
		t.Fatalf("titlePending for a fork = (%v, %v), want false: a fork is not titled again", pending, err)
	}
	conv.maybeTitle(ctx, child)
	time.Sleep(20 * time.Millisecond)
	if calls.Load() != 0 {
		t.Fatalf("title generator called %d times for a fork, want 0", calls.Load())
	}
	if got := sessionMeta(t, log, child).Title; got != want {
		t.Fatalf("fork title = %q, want %q kept", got, want)
	}
}

type titleProfileModel struct {
	profile types.ModelProfile
}

func (m *titleProfileModel) Profile() types.ModelProfile { return m.profile }

func (m *titleProfileModel) Generate(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return nil
}

// cheapestTestRule mirrors the profile rule the std hook owns: an explicit
// name wins, otherwise the lowest input+output price with ties going to the
// lexicographically smaller name.
func cheapestTestRule(profiles map[string]types.ModelProfile, requested string) string {
	if requested != "" {
		return requested
	}
	best := ""
	var bestCost float64
	for name, p := range profiles {
		cost := p.Pricing.Input + p.Pricing.Output
		if best == "" || cost < bestCost || (cost == bestCost && name < best) {
			best, bestCost = name, cost
		}
	}
	return best
}

func testTitleHook() TitleHook {
	return func(_ *Stack, requested string, profiles map[string]types.ModelProfile) (string, TitleFunc) {
		profile := cheapestTestRule(profiles, requested)
		if profile == "" {
			return "", nil
		}
		return profile, TitleFunc(func(context.Context, []types.Block) (string, error) {
			return "Hooked", nil
		})
	}
}

func TestTitleProfileOption(t *testing.T) {
	big := &titleProfileModel{profile: types.ModelProfile{Name: "big", Pricing: types.Pricing{Input: 2}}}
	small := &titleProfileModel{profile: types.ModelProfile{Name: "small", Pricing: types.Pricing{Input: 1}}}
	stack, err := testBuild(WithModels(big, small))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if got := stack.TitleProfile(); got != "" {
		t.Fatalf("bare build title profile = %q, want empty without a hook", got)
	}
	if stack.titleGenerate != nil {
		t.Fatal("bare build bound a title generator, want none without a hook")
	}
	stack, err = testBuild(WithModels(big, small), WithTitleProfile("big"))
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if got := stack.TitleProfile(); got != "big" {
		t.Fatalf("explicit title profile = %q, want big", got)
	}
}

func TestTitleHookBinding(t *testing.T) {
	big := &titleProfileModel{profile: types.ModelProfile{Name: "big", Pricing: types.Pricing{Input: 2}}}
	small := &titleProfileModel{profile: types.ModelProfile{Name: "small", Pricing: types.Pricing{Input: 1}}}

	t.Run("hook-resolves-profile-and-binds-generator", func(t *testing.T) {
		stack, err := testBuild(WithModels(big, small), WithTitleHook(testTitleHook()))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if got := stack.TitleProfile(); got != "small" {
			t.Fatalf("hook title profile = %q, want the cheapest profile small", got)
		}
		if stack.titleGenerate == nil {
			t.Fatal("hook left no bound generator on the stack")
		}
	})

	t.Run("explicit-unknown-profile-still-builds", func(t *testing.T) {
		stack, err := testBuild(WithModels(big), WithTitleProfile("absent"), WithTitleHook(testTitleHook()))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if got := stack.TitleProfile(); got != "absent" {
			t.Fatalf("title profile = %q, want the explicit name to win", got)
		}
	})

	t.Run("no-candidates-and-no-explicit-profile-binds-nothing", func(t *testing.T) {
		stack, err := testBuild(WithTitleHook(testTitleHook()))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if got := stack.TitleProfile(); got != "" {
			t.Fatalf("title profile = %q, want empty", got)
		}
		if stack.titleGenerate != nil {
			t.Fatal("hook bound a generator without any profile, want none")
		}
	})
}

func TestRequestHumanTool(t *testing.T) {
	tool, err := NewRequestHumanTool()
	if err != nil {
		t.Fatalf("new tool: %v", err)
	}
	if tool.Spec().Name != RequestHumanName {
		t.Fatalf("name = %q, want %q", tool.Spec().Name, RequestHumanName)
	}
	if err := CheckToolCollisions([]RegisteredTool{
		{Spec: types.ToolSpec{Name: RequestHumanName}, Source: "user"},
	}); err == nil {
		t.Fatal("user registration under request_human returned no collision error")
	}
	res, err := CallTool(context.Background(),
		ToolSetFunc(func(string) (types.Tool, bool) { return tool, true }),
		RequestHumanName,
		jsontext.Value(`{"reason":"needs a human approval","skill":"refunds","fields":{"order":"o-1"}}`),
	)
	if res.Outcome != 0 || len(res.Content) != 0 {
		t.Fatalf("result = %+v, want the zero ToolResult", res)
	}
	he, ok := errors.AsType[*types.HandoffError](err)
	if !ok {
		t.Fatalf("error %T, want *types.HandoffError", err)
	}
	if he.Context.Reason != "needs a human approval" || he.Context.Skill != "refunds" || he.Context.Fields["order"] != "o-1" {
		t.Fatalf("context = %+v, want the model's reason carried", he.Context)
	}
}
