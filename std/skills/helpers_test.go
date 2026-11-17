package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/sandbox"
)

// scenarioModel is the scripted model behind every scenario build: it
// records each request and emits one queued tool-use turn per call before
// finishing, so sibling tests drive skill tools turn by turn.
type scenarioModel struct {
	mu       sync.Mutex
	requests []types.ModelRequest
	steps    []types.ToolUse
	emitted  int
}

func (m *scenarioModel) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}}
}

func (m *scenarioModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	var step *types.ToolUse
	if m.emitted < len(m.steps) {
		s := m.steps[m.emitted]
		step = &s
		m.emitted++
	}
	m.mu.Unlock()
	return func(yield func(types.ModelChunk, error) bool) {
		if step != nil {
			yield(types.ModelChunk{Kind: types.DeltaToolArgs, ToolUse: step}, nil)
			yield(types.ModelChunk{Finish: types.FinishToolUse}, nil)
			return
		}
		yield(types.ModelChunk{Kind: types.DeltaText, Delta: "done"}, nil)
		yield(types.ModelChunk{Finish: types.FinishStop}, nil)
	}
}

func (m *scenarioModel) recorded() []types.ModelRequest {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]types.ModelRequest(nil), m.requests...)
}

// toolStep builds a ToolUse whose Args is the JSON encoding of args.
func toolStep(t *testing.T, id, name string, args any) types.ToolUse {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal %s args: %v", name, err)
	}
	return types.ToolUse{ID: id, Name: name, Args: raw}
}

// memoryStores wires the memory store set every scenario runs against.
// Tests that assert on history build their own set here and hand it back
// through gohan.WithStores, so the stack's session log is the instance
// they hold; the runs store stays with the conversation either way.
func memoryStores() (stores.SessionLog, stores.Stores) {
	log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	set := stores.Stores{
		SessionLog: log,
		Runs: stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		),
		Checkpoints: stores.NewMemoryCheckpoints(
			stores.WithMemoryCheckpointClock(time.Now),
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
		),
	}
	return log, set
}

// scenarioStackStores carries the shared Build wiring so the scenario
// helpers stay byte-identical in configuration.
func scenarioStackStores(t *testing.T, model *scenarioModel, tools []types.Tool, provider types.ContextProvider, opts ...gohan.Option) (*gohan.Stack, stores.Stores) {
	t.Helper()
	_, set := memoryStores()
	buildOpts := append([]gohan.Option{
		gohan.WithStores(set),
		gohan.WithModels(model),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "chat"},
			Profile: "native",
			Tools:   tools,
			Assemble: func(ctx context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				// The catalog provider travels in the static slot so the
				// stable prefix renders it into every recorded request.
				in.Providers = map[types.ContextSlot][]types.ContextProvider{types.SlotStatic: {provider}}
				return std.NewStablePrefix().Assemble(ctx, in)
			},
		}),
		gohan.WithEgressClient(func(types.EgressPolicy) *http.Client { return http.DefaultClient }),
	}, opts...)
	stack, err := gohan.Build(buildOpts...)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	return stack, set
}

// scenarioConversation is scenarioBuild with the session log returned, so
// assertions can load the history the conversation wrote.
func scenarioConversation(t *testing.T, model *scenarioModel, tools []types.Tool, provider types.ContextProvider, opts ...gohan.Option) (gohan.Conversation, stores.SessionLog) {
	t.Helper()
	stack, set := scenarioStackStores(t, model, tools, provider, opts...)
	conv, err := gohan.NewNativeConversation(stack, "chat",
		gohan.WithConversationRuns(set.Runs),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new native conversation: %v", err)
	}
	return conv, set.SessionLog
}

// scenarioConversationStack is scenarioConversation with the Stack returned, so a
// test can explain the same Stack its runs executed on.
func scenarioConversationStack(t *testing.T, model *scenarioModel, tools []types.Tool, provider types.ContextProvider, opts ...gohan.Option) (gohan.Conversation, stores.SessionLog, *gohan.Stack) {
	t.Helper()
	stack, set := scenarioStackStores(t, model, tools, provider, opts...)
	conv, err := gohan.NewNativeConversation(stack, "chat",
		gohan.WithConversationRuns(set.Runs),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))),
	)
	if err != nil {
		t.Fatalf("new native conversation: %v", err)
	}
	return conv, set.SessionLog, stack
}

// sendTurn runs one user turn on session "s1" and returns every event plus
// the terminal error, so guard-block paths keep their events observable
// instead of failing the send.
func sendTurn(t *testing.T, conv gohan.Conversation, ctx context.Context, text string) ([]types.Event, error) {
	t.Helper()
	msg := types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: text}}}
	var events []types.Event
	for ev, err := range conv.Send(ctx, "s1", msg) {
		if err != nil {
			return events, err
		}
		events = append(events, ev)
	}
	return events, nil
}

// userCtx carries the scenario principal and, when set, the run telemetry
// the skill tools count through.
func userCtx(tel types.Telemetry) context.Context {
	ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "t1", Subject: "u1"})
	if tel != nil {
		ctx = types.WithTelemetry(ctx, tel)
	}
	return ctx
}

// history loads session "s1" for the scenario principal.
func history(t *testing.T, log stores.SessionLog) stores.History {
	t.Helper()
	h, err := log.Load(userCtx(nil), "s1")
	if err != nil {
		t.Fatalf("load session: %v", err)
	}
	return h
}

// resultTexts walks the recorded history and returns every types.Text
// carried inside tool results, in message order.
func resultTexts(h stores.History) []types.Text {
	var texts []types.Text
	for _, msg := range h.Messages {
		for _, b := range msg.Blocks {
			res, ok := b.(types.ToolResult)
			if !ok {
				continue
			}
			for _, c := range res.Content {
				if txt, ok := c.(types.Text); ok {
					texts = append(texts, txt)
				}
			}
		}
	}
	return texts
}

// metricCall is one recorded emission: a counter increment or a gauge
// value with its attributes.
type metricCall struct {
	name  string
	n     int64
	attrs []types.Attr
}

// skillTelemetry records every emission so subtests can assert exact
// counts and label values.
type skillTelemetry struct {
	mu    sync.Mutex
	calls []metricCall
}

var _ types.Telemetry = (*skillTelemetry)(nil)

func newSkillTelemetry() *skillTelemetry { return &skillTelemetry{} }

func (t *skillTelemetry) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (t *skillTelemetry) Count(_ context.Context, name string, n int64, attrs ...types.Attr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls = append(t.calls, metricCall{name: name, n: n, attrs: append([]types.Attr(nil), attrs...)})
}

// Gauge exists under the harness contract's name; the port declares the
// same observation as Record, which carries it.
func (t *skillTelemetry) Gauge(ctx context.Context, name string, v float64, attrs ...types.Attr) {
	t.Record(ctx, name, v, attrs...)
}

func (t *skillTelemetry) Record(_ context.Context, name string, v float64, attrs ...types.Attr) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls = append(t.calls, metricCall{name: name, n: int64(v), attrs: append([]types.Attr(nil), attrs...)})
}

func (t *skillTelemetry) countFor(name string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	var total int64
	for _, c := range t.calls {
		if c.name == name {
			total += c.n
		}
	}
	return total
}

func (t *skillTelemetry) attrValues(name, key string) []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var values []string
	for _, c := range t.calls {
		if c.name != name {
			continue
		}
		for _, a := range c.attrs {
			if a.Key == key {
				values = append(values, fmt.Sprint(a.Value))
			}
		}
	}
	return values
}

// sandboxCall is one recorded fake sandbox invocation: the tool name plus
// its decoded string arguments.
type sandboxCall struct {
	tool string
	args map[string]string
}

// fakeSandbox stands in for sandbox.ToolSet: write_file and run_code
// record their calls and return a fixed success text, so subtests assert
// what run_skill_script invoked without touching a host process.
type fakeSandbox struct {
	mu    sync.Mutex
	calls []sandboxCall
}

var _ sandbox.ToolSet = (*fakeSandbox)(nil)

func newFakeSandbox() *fakeSandbox { return &fakeSandbox{} }

type fakeWriteArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type fakeRunArgs struct {
	Code string `json:"code"`
}

func (f *fakeSandbox) Tools() []types.Tool {
	writeFile, err := gohan.NewTool("write_file", "Write a file into the fake workspace.",
		func(_ context.Context, a fakeWriteArgs) ([]types.Block, error) {
			f.record("write_file", map[string]string{"path": a.Path, "content": a.Content})
			return []types.Block{types.Text{Text: "ok"}}, nil
		},
		gohan.WithEffect(types.SideEffect),
	)
	if err != nil {
		panic(err)
	}
	runCode, err := gohan.NewTool("run_code", "Run code in the fake workspace.",
		func(_ context.Context, a fakeRunArgs) ([]types.Block, error) {
			f.record("run_code", map[string]string{"code": a.Code})
			return []types.Block{types.Text{Text: "ok"}}, nil
		},
		gohan.WithEffect(types.SideEffect),
	)
	if err != nil {
		panic(err)
	}
	return []types.Tool{writeFile, runCode}
}

func (f *fakeSandbox) record(tool string, args map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, sandboxCall{tool: tool, args: args})
}

func (f *fakeSandbox) callsOf(tool string) []map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []map[string]string
	for _, c := range f.calls {
		if c.tool == tool {
			out = append(out, c.args)
		}
	}
	return out
}

func (f *fakeSandbox) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

// writeSkill materializes one SKILL.md fixture plus extra files, so each
// scenario owns its skill bytes exactly.
func writeSkill(t *testing.T, dir, name, frontmatter, body string, files map[string]string) string {
	t.Helper()
	skillDir := filepath.Join(dir, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill %s: %v", name, err)
	}
	skillMd := "---\n" + frontmatter + "\n---\n" + body
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillMd), 0o644); err != nil {
		t.Fatalf("write skill %s: %v", name, err)
	}
	for rel, content := range files {
		p := filepath.Join(skillDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return skillDir
}

// manySkills writes n deterministic skills so the catalog scenario can
// assert byte stability across runs.
func manySkills(t *testing.T, dir string, n int) []string {
	t.Helper()
	names := make([]string, 0, n)
	for i := range n {
		name := fmt.Sprintf("skill-%03d", i)
		writeSkill(t, dir, name,
			fmt.Sprintf("name: %s\ndescription: deterministic skill %03d", name, i),
			fmt.Sprintf("Body of %s.\n", name),
			nil)
		names = append(names, name)
	}
	return names
}
