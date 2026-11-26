package agui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// modelTurn is one scripted model call: the chunks it streams in order.
type modelTurn []types.ModelChunk

// modelFunc replays scripted turns in call order. gohantest.ScriptedModel
// has no exported helper for reasoning chunks, so the fixture scripts raw
// chunks directly.
type modelFunc struct {
	mu      sync.Mutex
	profile types.ModelProfile
	turns   []modelTurn
	calls   int
}

func (m *modelFunc) Profile() types.ModelProfile { return m.profile }

func (m *modelFunc) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		i := m.calls
		m.calls++
		m.mu.Unlock()
		if i >= len(m.turns) {
			yield(types.ModelChunk{}, errors.New("fixture: no scripted turns left"))
			return
		}
		for _, chunk := range m.turns[i] {
			if ctx.Err() != nil {
				return
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

// fixture wires one memory-store stack, the AG-UI server over it and the
// httptest transport. Every scenario gets its own fixture; nothing is
// shared across subtests.
type fixture struct {
	sessions  *stores.MemorySessionLog
	runs      *stores.MemoryRuns
	events    *stores.MemoryEventLog
	cps       *stores.MemoryCheckpoints
	model     types.Model
	stack     *gohan.Stack
	server    *Server
	http      *httptest.Server
	principal types.Principal
}

// testRunLimits is permissive: fixture stacks that do not exercise limits
// keep their previous unbounded behavior.
var testRunLimits = types.RunLimits{
	MaxTurns:            1 << 20,
	MaxToolCalls:        1 << 20,
	MaxCost:             1e9,
	MaxWallClock:        time.Hour,
	SoftRatio:           0.8,
	MaxDepth:            16,
	MaxParallelChildren: 64,
	MaxParallelTools:    16,
}

func newFixture(t *testing.T, profile types.ModelProfile, turns ...modelTurn) *fixture {
	return newFixtureWithTools(t, profile, nil, turns...)
}

// newFixtureWithModel wires the fixture stack around an explicit model, so
// a subtest can gate a scripted model mid-run without duplicating the
// wiring.
func newFixtureWithModel(t *testing.T, model types.Model, tools []types.Tool) *fixture {
	t.Helper()
	f := &fixture{
		sessions: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		runs: stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		),
		events:    stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
		cps:       stores.NewMemoryCheckpoints(),
		principal: types.Principal{Subject: "u1", Tenant: "t1"},
	}
	f.model = model
	stack, err := gohan.Build(
		gohan.WithStores(stores.Stores{SessionLog: f.sessions, Checkpoints: f.cps}),
		gohan.WithModels(f.model),
		gohan.WithLimitBaseline(testRunLimits),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "chat"},
			Profile: model.Profile().Name,
			Tools:   tools,
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("build stack: %v", err)
	}
	f.stack = stack
	srv, err := NewServer(
		f.factory,
		WithEventLog(f.events),
		WithRuns(f.runs),
		WithCheckpoints(f.cps),
		WithSessionLog(f.sessions),
		WithPrincipal(f.principal),
	)
	if err != nil {
		t.Fatalf("new server: %v", err)
	}
	f.server = srv
	f.http = httptest.NewServer(srv.Handler())
	t.Cleanup(f.http.Close)
	return f
}

func newFixtureWithTools(t *testing.T, profile types.ModelProfile, tools []types.Tool, turns ...modelTurn) *fixture {
	t.Helper()
	return newFixtureWithModel(t, &modelFunc{profile: profile, turns: turns}, tools)
}

// factory builds one conversation over the fixture's stores, the same shape
// a second pod would build.
func (f *fixture) factory(tools []types.Tool) (gohan.Conversation, error) {
	return gohan.NewNativeConversationWithTools(f.stack, "chat", tools,
		gohan.WithConversationRuns(f.runs),
		gohan.WithConversationEventLog(f.events),
	)
}

// sseFrame is one decoded SSE id/data pair.
type sseFrame struct {
	id   string
	data json.RawMessage
	typ  EventType
}

// post sends one run input over the fixture transport and returns the
// parsed SSE frames.
func (f *fixture) post(t *testing.T, in RunAgentInput) []sseFrame {
	t.Helper()
	return postAt(t, f.http.URL, in)
}

// postAt posts one run input to one server base URL and returns the parsed
// SSE frames. The client deadline is mandatory: a stuck stream fails the
// test instead of hanging it.
func postAt(t *testing.T, base string, in RunAgentInput) []sseFrame {
	t.Helper()
	body, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal run input: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/run", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s/run: %v", base, err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("POST %s/run status = %d, want 200", base, res.StatusCode)
	}
	return parseSSE(t, res.Body)
}

// parseSSE scans the stream into frames and stops after the first terminal
// frame or at EOF.
func parseSSE(t *testing.T, r io.Reader) []sseFrame {
	t.Helper()
	var frames []sseFrame
	var cur sseFrame
	open := false
	flush := func() {
		if open {
			frames = append(frames, cur)
			open = false
		}
	}
	done := false
	sc := bufio.NewScanner(r)
	for !done && sc.Scan() {
		line := sc.Text()
		switch {
		case strings.TrimSpace(line) == "":
			flush()
		case strings.HasPrefix(line, "id:"):
			cur, open = sseFrame{}, true
			cur.id = strings.TrimSpace(strings.TrimPrefix(line, "id:"))
		case strings.HasPrefix(line, "data:"):
			if !open {
				cur, open = sseFrame{}, true
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			cur.data = json.RawMessage(payload)
			var probe struct {
				Type EventType `json:"type"`
			}
			if err := json.Unmarshal(cur.data, &probe); err != nil {
				t.Fatalf("decode sse data %s: %v", payload, err)
			}
			cur.typ = probe.Type
			if probe.Type == TypeRunFinished || probe.Type == TypeRunError {
				done = true
			}
		}
	}
	flush()
	if err := sc.Err(); err != nil {
		t.Fatalf("scan sse: %v", err)
	}
	if len(frames) == 0 {
		t.Fatal("POST /run stream carried no frames")
	}
	return frames
}

// requireFinished asserts the stream ended in a successful terminal frame
// and fails with the wire error otherwise.
func requireFinished(t *testing.T, frames []sseFrame) {
	t.Helper()
	last := frames[len(frames)-1]
	if last.typ == TypeRunError {
		var re RunError
		if err := json.Unmarshal(last.data, &re); err != nil {
			t.Fatalf("decode RUN_ERROR frame: %v", err)
		}
		t.Fatalf("run errored: %s: %s", re.Code, re.Message)
	}
	if last.typ != TypeRunFinished {
		t.Fatalf("last frame type = %s, want RUN_FINISHED", last.typ)
	}
}

// decodeFrames decodes every frame of one type.
func decodeFrames[T any](t *testing.T, frames []sseFrame, typ EventType) []T {
	t.Helper()
	var out []T
	for _, fr := range frames {
		if fr.typ != typ {
			continue
		}
		var v T
		if err := json.Unmarshal(fr.data, &v); err != nil {
			t.Fatalf("decode %s frame %s: %v", typ, fr.data, err)
		}
		out = append(out, v)
	}
	return out
}

// readEvents reads one run's recorded events from the start.
func readEvents(t *testing.T, ctx context.Context, log *stores.MemoryEventLog, runID string) []stores.Event {
	t.Helper()
	var out []stores.Event
	for ev, err := range log.Read(ctx, runID, 0) {
		if err != nil {
			t.Fatalf("read events for run %s: %v", runID, err)
		}
		out = append(out, ev)
	}
	return out
}

// firstAssistantMessage returns the run's assistant message event.
func firstAssistantMessage(t *testing.T, evs []stores.Event) types.AssistantMessage {
	t.Helper()
	for _, ev := range evs {
		if a, ok := ev.Payload.(types.AssistantMessage); ok {
			return a
		}
	}
	t.Fatal("no AssistantMessage event recorded for the run")
	return types.AssistantMessage{}
}
