package gohan_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/telemetry"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

type promptScenarioUnreachable struct{}

func (promptScenarioUnreachable) Prompt(_ context.Context, _, _ string) (types.Prompt, error) {
	return types.Prompt{}, errors.New("gohan test: prompt source unreachable")
}

type promptScenarioStaticSource struct {
	mu sync.Mutex
	p  types.Prompt
	n  int
}

func (s *promptScenarioStaticSource) Prompt(_ context.Context, _, _ string) (types.Prompt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	return s.p, nil
}

func (s *promptScenarioStaticSource) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

type promptScenarioCountingSource struct {
	mu sync.Mutex
	n  int
}

func (s *promptScenarioCountingSource) Prompt(_ context.Context, _, _ string) (types.Prompt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	return types.Prompt{}, errors.New("gohan test: counting source must not be called")
}

func (s *promptScenarioCountingSource) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.n
}

func promptScenarioAttr(attrs []types.Attr, key string) (string, bool) {
	for _, a := range attrs {
		if a.Key == key {
			v, ok := a.Value.(string)
			return v, ok
		}
	}
	return "", false
}

func promptScenarioSystemHas(req types.ModelRequest, want string) bool {
	for _, b := range req.System {
		if t, ok := b.(types.Text); ok && t.Text == want {
			return true
		}
	}
	return false
}

func promptScenarioStores() stores.Stores {
	return stores.Stores{
		SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		Runs:        stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom)),
		Checkpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(time.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom)),
		Audit:       stores.NewMemoryAuditLog(),
		EventLog:    stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
	}
}

func promptScenarioNew(t *testing.T, tel types.Telemetry, model types.Model, extra ...gohan.Option) (*gohan.Stack, *stores.MemoryAuditLog, *stores.MemoryRuns, *stores.MemoryEventLog) {
	t.Helper()
	audit := stores.NewMemoryAuditLog()
	runs := stores.NewMemoryRuns(stores.WithMemoryRunClock(time.Now), stores.WithMemoryRunInfo(types.RunInfoFrom))
	events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
	s := promptScenarioStores()
	s.Runs = runs
	s.Audit = audit
	s.EventLog = events
	opts := append([]gohan.Option{
		gohan.AllowAnonymous(),
		gohan.WithTelemetry(tel),
		gohan.WithStores(s),
		gohan.WithModels(model),
	}, extra...)
	stack, err := gohan.Build(opts...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return stack, audit, runs, events
}

func promptScenarioSend(t *testing.T, conv gohan.Conversation, tel types.Telemetry) {
	t.Helper()
	ctx := types.WithTelemetry(types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"}), tel)
	for _, sendErr := range conv.Send(ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}) {
		if sendErr != nil {
			t.Fatalf("send: %v", sendErr)
		}
	}
}

// promptScenarioForeignRuntime is a minimal foreign backend. It binds the
// conversation-supplied AgentRun and drives one governed model call per
// run: the contract a real backend follows over AgentRun.Model and
// AgentRun.Assemble. runtime.NewNative is not drivable here — the foreign
// conversation ships no effect callbacks, which the native runtime's
// phases require.
type promptScenarioForeignRuntime struct {
	ag runtime.AgentRun
}

func (r *promptScenarioForeignRuntime) Name() string                         { return "prompt-scenario" }
func (r *promptScenarioForeignRuntime) Granularity() runtime.StepGranularity { return runtime.GranularityTurn }

func (r *promptScenarioForeignRuntime) Start(_ context.Context, ag runtime.AgentRun) (runtime.State, error) {
	r.ag = ag
	return runtime.State{}, nil
}

func (r *promptScenarioForeignRuntime) Step(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	req, err := r.ag.Assemble(ctx, types.AssembleInput{History: r.ag.History.Messages, Input: r.ag.Input})
	if err != nil {
		return st, nil, runtime.DoneStatus, err
	}
	for _, gerr := range r.ag.Model.Generate(ctx, req) {
		if gerr != nil {
			return st, nil, runtime.DoneStatus, gerr
		}
	}
	return runtime.State{Turn: st.Turn + 1, HistoryVersion: st.HistoryVersion + 1}, nil, runtime.DoneStatus, nil
}

func TestPromptScenarios(t *testing.T) {
	t.Run("telemetry.prompt-source-outage", func(t *testing.T) {
		tel := &releaseTelemetry{}
		model := gohantest.NewScriptedModel(types.ModelProfile{Name: "primary"}, gohantest.Text("ok"))
		met, err := telemetry.Build(tel, telemetry.DefaultMetrics)
		if err != nil {
			t.Fatalf("metrics build: %v", err)
		}
		resolver, err := telemetry.NewPromptResolver(promptScenarioUnreachable{}, map[string]string{"assist": "embedded fallback text"}, met)
		if err != nil {
			t.Fatalf("resolver: %v", err)
		}
		native := gohan.NativeSpec{
			Request:   gohan.FlowRequest{Name: "chat"},
			Profile:   "primary",
			PromptRef: &gohan.PromptRef{Name: "assist", Label: "production"},
			Assemble:  std.StablePrefix{}.Assemble,
		}
		stack, audit, runs, events := promptScenarioNew(t, met, model,
			gohan.WithPromptSource(resolver),
			gohan.WithNativeAgent(native),
		)
		conv, err := gohan.NewNativeConversation(stack, "chat",
			gohan.WithConversationRuns(runs),
			gohan.WithConversationEventLog(events),
		)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		promptScenarioSend(t, conv, met)

		reqs := model.Requests()
		if len(reqs) == 0 {
			t.Fatal("no model request recorded")
		}
		if !promptScenarioSystemHas(reqs[0], "embedded fallback text") {
			t.Fatalf("model request system holds no fallback text: %v", reqs[0].System)
		}

		span, ok := tel.span(gohan.SpanRun)
		if !ok {
			t.Fatalf("span %q missing among spans", gohan.SpanRun)
		}
		if v, ok := promptScenarioAttr(span.attrs, types.KeyPromptVersion); !ok || v != "fallback" {
			t.Fatalf("run span %s = %q, %v; want \"fallback\"", types.KeyPromptVersion, v, ok)
		}
		if v, ok := promptScenarioAttr(span.attrs, types.KeyPromptName); !ok || v != "assist" {
			t.Fatalf("run span %s = %q, %v; want \"assist\"", types.KeyPromptName, v, ok)
		}

		rec, ok := tel.record(telemetry.MetricPromptFallback)
		if !ok {
			t.Fatalf("metric %q missing among records", telemetry.MetricPromptFallback)
		}
		if rec.value != 1 {
			t.Fatalf("metric %q value = %v, want 1", telemetry.MetricPromptFallback, rec.value)
		}
		if v, ok := promptScenarioAttr(rec.attrs, "name"); !ok || v != "assist" {
			t.Fatalf("metric label name = %q, %v; want \"assist\"", v, ok)
		}

		var auditOK bool
		for r, err := range audit.Read(context.Background(), "s1") {
			if err != nil {
				t.Fatalf("audit read: %v", err)
			}
			if r.Kind != stores.AuditRunStarted {
				continue
			}
			if r.PromptName != "assist" || r.PromptVersion != "fallback" {
				t.Fatalf("run.started audit prompt attribution = %q/%q, want assist/fallback", r.PromptName, r.PromptVersion)
			}
			auditOK = true
			break
		}
		if !auditOK {
			t.Fatal("no run.started audit record with prompt attribution")
		}
	})

	t.Run("telemetry.langfuse-preset", func(t *testing.T) {
		tel := &releaseTelemetry{}
		model := gohantest.NewScriptedModel(types.ModelProfile{Name: "primary"}, gohantest.Text("ok"))
		met, err := telemetry.Build(tel, telemetry.DefaultMetrics)
		if err != nil {
			t.Fatalf("metrics build: %v", err)
		}
		src := &promptScenarioStaticSource{p: types.Prompt{Name: "assist", Label: "production", Version: "7", Text: "resolved instruction"}}
		resolver, err := telemetry.NewPromptResolver(src, map[string]string{"assist": "embedded fallback text"}, met)
		if err != nil {
			t.Fatalf("resolver: %v", err)
		}
		decorated, err := telemetry.Decorate(met, telemetry.Langfuse())
		if err != nil {
			t.Fatalf("decorate: %v", err)
		}
		native := gohan.NativeSpec{
			Request:   gohan.FlowRequest{Name: "chat"},
			Profile:   "primary",
			PromptRef: &gohan.PromptRef{Name: "assist", Label: "production"},
			Assemble:  std.StablePrefix{}.Assemble,
		}
		stack, _, runs, events := promptScenarioNew(t, decorated, model,
			gohan.WithPromptSource(resolver),
			gohan.WithNativeAgent(native),
			gohan.WithReleaseIdentity("rel-1", "", ""),
		)
		conv, err := gohan.NewNativeConversation(stack, "chat",
			gohan.WithConversationRuns(runs),
			gohan.WithConversationEventLog(events),
		)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		promptScenarioSend(t, conv, decorated)

		reqs := model.Requests()
		if len(reqs) == 0 {
			t.Fatal("no model request recorded")
		}
		if !promptScenarioSystemHas(reqs[0], "resolved instruction") {
			t.Fatalf("model request system holds no resolved instruction: %v", reqs[0].System)
		}

		span, ok := tel.span(gohan.SpanRun)
		if !ok {
			t.Fatalf("span %q missing among spans", gohan.SpanRun)
		}
		for _, check := range []struct{ key, want string }{
			{"langfuse.session.id", "s1"},
			{"langfuse.release", "rel-1"},
			{"langfuse.prompt.version", "7"},
			{"langfuse.prompt.name", "assist"},
		} {
			if v, ok := promptScenarioAttr(span.attrs, check.key); !ok || v != check.want {
				t.Fatalf("run span %s = %q, %v; want %q", check.key, v, ok, check.want)
			}
		}

		tel.mu.Lock()
		for _, s := range tel.spans {
			if _, ok := promptScenarioAttr(s.attrs, "langfuse.observation.input"); ok {
				tel.mu.Unlock()
				t.Fatalf("span %q carries dropped content key langfuse.observation.input", s.name)
			}
		}
		tel.mu.Unlock()

		decorated.StartSpan(context.Background(), "probe", types.String("langfuse.observation.input", "secret"))
		tel.mu.Lock()
		if len(tel.spans) == 0 {
			tel.mu.Unlock()
			t.Fatal("probe span not recorded")
		}
		last := tel.spans[len(tel.spans)-1]
		tel.mu.Unlock()
		if last.name != "probe" {
			t.Fatalf("last recorded span = %q, want \"probe\"", last.name)
		}
		if _, ok := promptScenarioAttr(last.attrs, "langfuse.observation.input"); ok {
			t.Fatal("probe span carried dropped content key langfuse.observation.input")
		}
	})

	t.Run("build-validation", func(t *testing.T) {
		model := gohantest.NewScriptedModel(types.ModelProfile{Name: "primary"}, gohantest.Text("ok"))
		src := &promptScenarioStaticSource{p: types.Prompt{Name: "assist", Version: "1", Text: "resolved"}}

		_, err := gohan.Build(
			gohan.AllowAnonymous(),
			gohan.WithModels(model),
			gohan.WithStores(promptScenarioStores()),
			gohan.WithPromptSource(src),
			gohan.WithNativeAgent(gohan.NativeSpec{
				Request:     gohan.FlowRequest{Name: "chat"},
				Profile:     "primary",
				Instruction: []types.Block{types.Text{Text: "literal"}},
				PromptRef:   &gohan.PromptRef{Name: "assist"},
				Assemble:    std.StablePrefix{}.Assemble,
			}),
		)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("build err = %v, want mutually exclusive", err)
		}

		_, err = gohan.Build(
			gohan.AllowAnonymous(),
			gohan.WithModels(model),
			gohan.WithStores(promptScenarioStores()),
			gohan.WithNativeAgent(gohan.NativeSpec{
				Request:   gohan.FlowRequest{Name: "chat"},
				Profile:   "primary",
				PromptRef: &gohan.PromptRef{Name: "assist"},
				Assemble:  std.StablePrefix{}.Assemble,
			}),
		)
		if err == nil || !strings.Contains(err.Error(), "needs WithPromptSource") {
			t.Fatalf("build err = %v, want needs WithPromptSource", err)
		}

		_, err = gohan.Build(
			gohan.AllowAnonymous(),
			gohan.WithModels(model),
			gohan.WithStores(promptScenarioStores()),
			gohan.WithPromptSource(src),
			gohan.WithNativeAgent(gohan.NativeSpec{
				Request:   gohan.FlowRequest{Name: "chat"},
				Profile:   "primary",
				PromptRef: &gohan.PromptRef{Label: "production"},
				Assemble:  std.StablePrefix{}.Assemble,
			}),
		)
		if err == nil || !strings.Contains(err.Error(), "needs a name") {
			t.Fatalf("build err = %v, want needs a name", err)
		}
	})

	t.Run("literal-instruction", func(t *testing.T) {
		tel := &releaseTelemetry{}
		model := gohantest.NewScriptedModel(types.ModelProfile{Name: "primary"}, gohantest.Text("ok"))
		met, err := telemetry.Build(tel, telemetry.DefaultMetrics)
		if err != nil {
			t.Fatalf("metrics build: %v", err)
		}
		src := &promptScenarioCountingSource{}
		resolver, err := telemetry.NewPromptResolver(src, map[string]string{"assist": "embedded fallback text"}, met)
		if err != nil {
			t.Fatalf("resolver: %v", err)
		}
		native := gohan.NativeSpec{
			Request:     gohan.FlowRequest{Name: "chat"},
			Profile:     "primary",
			Instruction: []types.Block{types.Text{Text: "literal instruction"}},
			Assemble:    std.StablePrefix{}.Assemble,
		}
		stack, _, runs, events := promptScenarioNew(t, met, model,
			gohan.WithPromptSource(resolver),
			gohan.WithNativeAgent(native),
		)
		conv, err := gohan.NewNativeConversation(stack, "chat",
			gohan.WithConversationRuns(runs),
			gohan.WithConversationEventLog(events),
		)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		promptScenarioSend(t, conv, met)

		if n := src.count(); n != 0 {
			t.Fatalf("prompt source calls = %d, want 0", n)
		}
		reqs := model.Requests()
		if len(reqs) == 0 {
			t.Fatal("no model request recorded")
		}
		if !promptScenarioSystemHas(reqs[0], "literal instruction") {
			t.Fatalf("model request system holds no literal instruction: %v", reqs[0].System)
		}
	})

	t.Run("foreign-reference", func(t *testing.T) {
		tel := &releaseTelemetry{}
		model := gohantest.NewScriptedModel(types.ModelProfile{Name: "primary"}, gohantest.Text("ok"))
		met, err := telemetry.Build(tel, telemetry.DefaultMetrics)
		if err != nil {
			t.Fatalf("metrics build: %v", err)
		}
		src := &promptScenarioStaticSource{p: types.Prompt{Name: "assist", Label: "production", Version: "9", Text: "foreign resolved"}}
		resolver, err := telemetry.NewPromptResolver(src, map[string]string{"assist": "embedded fallback text"}, met)
		if err != nil {
			t.Fatalf("resolver: %v", err)
		}
		foreign := gohan.ForeignSpec{
			Request:    gohan.FlowRequest{Name: "agent"},
			Profile:    "primary",
			PromptRef:  &gohan.PromptRef{Name: "assist", Label: "production"},
			Assemble:   std.StablePrefix{}.Assemble,
			NewRuntime: func() runtime.Runtime { return &promptScenarioForeignRuntime{} },
		}
		stack, _, runs, events := promptScenarioNew(t, met, model,
			gohan.WithPromptSource(resolver),
			gohan.WithForeignAgent(foreign),
		)
		conv, err := gohan.NewForeignConversation(stack, "agent",
			gohan.WithConversationRuns(runs),
			gohan.WithConversationEventLog(events),
		)
		if err != nil {
			t.Fatalf("new foreign conversation: %v", err)
		}
		promptScenarioSend(t, conv, met)

		if n := src.callCount(); n != 1 {
			t.Fatalf("prompt source calls = %d, want 1", n)
		}
		reqs := model.Requests()
		if len(reqs) == 0 {
			t.Fatal("no model request recorded")
		}
		// The resolved text is not asserted on the model request: a foreign
		// backend assembles its own request (AgentRun carries no instruction
		// field and the shipped backends pass History only), so the resolved
		// instruction never enters the backend's AssembleInput.System. The
		// run-span attribution below is the delivered contract.

		span, ok := tel.span(gohan.SpanRun)
		if !ok {
			t.Fatalf("span %q missing among spans", gohan.SpanRun)
		}
		if v, ok := promptScenarioAttr(span.attrs, types.KeyPromptVersion); !ok || v != "9" {
			t.Fatalf("run span %s = %q, %v; want \"9\"", types.KeyPromptVersion, v, ok)
		}
		if v, ok := promptScenarioAttr(span.attrs, types.KeyPromptName); !ok || v != "assist" {
			t.Fatalf("run span %s = %q, %v; want \"assist\"", types.KeyPromptName, v, ok)
		}
	})
}
