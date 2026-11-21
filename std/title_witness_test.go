package std_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"iter"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
)

type witnessRT struct{}

func (witnessRT) Name() string                         { return "witness.test" }
func (witnessRT) Granularity() runtime.StepGranularity { return runtime.GranularityTurn }

func (witnessRT) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	return runtime.State{}, nil
}

func (witnessRT) Step(context.Context, runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	return runtime.State{}, nil, runtime.DoneStatus, nil
}

// witnessModel serves the title call over the shared model surface and
// records each request with the run info its context carried.
type witnessModel struct {
	mu       sync.Mutex
	requests []types.ModelRequest
	runInfos []types.RunInfo
	doneSeen []bool
	done     atomic.Bool
}

func (m *witnessModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "cheap", Pricing: types.Pricing{Input: 1}}
}

func (m *witnessModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	info, _ := types.RunInfoFrom(ctx)
	m.mu.Lock()
	m.requests = append(m.requests, req)
	m.runInfos = append(m.runInfos, info)
	m.doneSeen = append(m.doneSeen, m.done.Load())
	m.mu.Unlock()
	return func(yield func(types.ModelChunk, error) bool) {
		if req.Metadata.CostTags.Feature == "title" {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: `"Witness Title"`}, nil)
			return
		}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok"}, nil)
	}
}

func witnessStores(t *testing.T) (*stores.MemorySessionLog, *stores.MemoryRuns) {
	t.Helper()
	log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	runs := stores.NewMemoryRuns(
		stores.WithMemoryRunClock(time.Now),
		stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			return types.RunInfo{Principal: p}, ok
		}),
	)
	return log, runs
}

func witnessConv(t *testing.T, stack *gohan.Stack, log *stores.MemorySessionLog, runs stores.Runs) gohan.Conversation {
	t.Helper()
	conv, err := gohan.NewConversation(stack, "chat", witnessRT{},
		gohan.WithConversationRuns(runs),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new conversation: %v", err)
	}
	return conv
}

func witnessSend(t *testing.T, conv gohan.Conversation, ctx context.Context, done *atomic.Bool) {
	t.Helper()
	for ev, err := range conv.Send(ctx, "sess-w", types.Message{
		Role: types.RoleUser,
		Blocks: []types.Block{types.Text{
			BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}},
			Text:      "refund please",
		}},
	}) {
		if err != nil {
			t.Fatalf("send: %v", err)
		}
		if _, ok := ev.(types.Done); ok {
			done.Store(true)
		}
	}
}

func witnessTitle(t *testing.T, log *stores.MemorySessionLog, ctx context.Context, want string) string {
	t.Helper()
	owner, err := log.Owner(ctx, "sess-w")
	if err != nil {
		t.Fatalf("owner: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		metas, _, err := log.Sessions(ctx, owner, stores.SessionQuery{Kinds: []stores.SessionKind{stores.SessionPrimary}})
		if err != nil {
			t.Fatalf("sessions: %v", err)
		}
		for _, m := range metas {
			if m.ID == "sess-w" {
				if m.Title == want || time.Now().After(deadline) {
					return m.Title
				}
			}
		}
		time.Sleep(time.Millisecond)
	}
}

func TestPresetTitleWitness(t *testing.T) {
	t.Run("preset-build-titles-after-the-primary-done", func(t *testing.T) {
		m := &witnessModel{}
		log, runs := witnessStores(t)
		opts := append(std.Agentic().Options(),
			gohan.WithModels(m),
			gohan.WithStores(stores.Stores{SessionLog: log}),
		)
		stack, err := gohan.Build(opts...)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if got := stack.TitleProfile(); got != "cheap" {
			t.Fatalf("title profile = %q, want the cheapest configured profile", got)
		}
		sum := sha256.Sum256([]byte(std.DefaultPrompts.TitleInstruction))
		wantHash := hex.EncodeToString(sum[:])
		if got := stack.Manifest().Prompts["TitleInstruction"]; got != wantHash {
			t.Fatalf("manifest TitleInstruction hash = %q, want %q", got, wantHash)
		}

		conv := witnessConv(t, stack, log, runs)
		ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t-a", Subject: "u1"})
		witnessSend(t, conv, ctx, &m.done)
		if got := witnessTitle(t, log, ctx, "Witness Title"); got != "Witness Title" {
			t.Fatalf("title = %q, want the generated title", got)
		}

		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.requests) != 1 {
			t.Fatalf("title model calls = %d, want 1", len(m.requests))
		}
		if !m.doneSeen[0] {
			t.Fatalf("title call ran before the primary Done was delivered")
		}
		req := m.requests[0]
		if len(req.Tools) != 0 {
			t.Errorf("tools = %v, want none on the automatic call", req.Tools)
		}
		if len(req.Options.ResponseSchema) != 0 {
			t.Errorf("request schema = %q, want none on the automatic call", req.Options.ResponseSchema)
		}
		if req.Metadata.CostTags.Feature != "title" {
			t.Errorf("request cost tag = %q, want title", req.Metadata.CostTags.Feature)
		}
		var instruction string
		for _, msg := range req.Messages {
			for _, b := range msg.Blocks {
				if txt, ok := b.(types.Text); ok && txt.BlockOrigin().Kind == types.OriginSystem {
					instruction += txt.Text
				}
			}
		}
		if instruction != std.DefaultPrompts.TitleInstruction {
			t.Fatalf("instruction = %q, want the manifest-hashed PromptSet value", instruction)
		}
		info := m.runInfos[0]
		if info.CostTags.Feature != "title" {
			t.Errorf("context cost tag = %q, want title on the child run info", info.CostTags.Feature)
		}
		if info.SessionID != "sess-w#title" || info.Depth != 1 || info.ParentRunID == "" {
			t.Fatalf("child run info = %+v, want a depth-1 child of the primary run", info)
		}
		row, err := runs.ByID(ctx, info.RunID)
		if err != nil {
			t.Fatalf("title run record: %v", err)
		}
		if row.ParentRunID != info.ParentRunID || row.Depth != 1 || row.SessionID != info.SessionID {
			t.Fatalf("run row = %+v, want the recorded child run %+v", row, info)
		}
	})

	t.Run("build-without-the-hook-starts-no-title", func(t *testing.T) {
		m := &witnessModel{}
		log, runs := witnessStores(t)
		stack, err := gohan.Build(
			gohan.WithModels(m),
			gohan.WithStores(stores.Stores{SessionLog: log}),
		)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if got := stack.TitleProfile(); got != "" {
			t.Fatalf("title profile = %q, want empty without a hook", got)
		}
		conv := witnessConv(t, stack, log, runs)
		ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t-a", Subject: "u1"})
		witnessSend(t, conv, ctx, &m.done)
		time.Sleep(20 * time.Millisecond)
		if got := witnessTitle(t, log, ctx, ""); got != "" {
			t.Fatalf("title = %q, want none without a hook", got)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if len(m.requests) != 0 {
			t.Fatalf("title model calls = %d, want none without a hook", len(m.requests))
		}
	})

	t.Run("explicit-profile-override-wins-through-the-hook", func(t *testing.T) {
		m := &witnessModel{}
		opts := append(std.Defaults(),
			gohan.WithModels(m),
			gohan.WithTitleProfile("gold"),
		)
		stack, err := gohan.Build(opts...)
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if got := stack.TitleProfile(); got != "gold" {
			t.Fatalf("title profile = %q, want the explicit name to win without failing the build", got)
		}
	})
}
