package agui

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

// TestTransportParity captures four representative runs over SSE and
// replays the same inputs over the WebSocket transport of the same server.
// The WebSocket frames carry no cursor, so the comparison ignores the SSE
// id: lines and requires identical decoded event JSON frame by frame.
func TestTransportParity(t *testing.T) {
	t.Parallel()

	lookup, err := gohan.NewTool[struct{ Q string }, string]("lookup", "lookup",
		func(_ context.Context, in struct{ Q string }) (string, error) {
			return "answer to " + in.Q, nil
		})
	if err != nil {
		t.Fatalf("build lookup tool: %v", err)
	}
	setCount, err := gohan.NewTool[struct{}, string]("set_count", "set shared count",
		func(ctx context.Context, _ struct{}) (string, error) {
			ctx = gohan.WithStatePatch(ctx, []types.PatchOp{{Op: "replace", Path: "/Count", Value: 7}})
			_, err := gohan.SetSharedState(ctx, struct{ Count int }{Count: 7})
			return "ok", err
		})
	if err != nil {
		t.Fatalf("build set_count tool: %v", err)
	}

	// One fixture drives every scenario in order: the model replays one
	// scripted turn per Generate call and each post finishes before the
	// next starts, so the turn consumption is deterministic.
	f := newFixtureWithTools(t,
		types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
		[]types.Tool{lookup, setCount},
		// t1: plain text run.
		modelTurn{
			{Kind: types.DeltaText, Delta: "hello"},
			{Finish: types.FinishStop},
		},
		// t2: server-side tool call followed by a closing text message.
		modelTurn{
			{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `{"q":`},
			{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup"}, Delta: `"hi"`},
			{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c1", Name: "lookup", Args: jsontext.Value(`{"q":"hi"}`)}},
			{Finish: types.FinishToolUse},
		},
		modelTurn{
			{Kind: types.DeltaText, Delta: "done"},
			{Finish: types.FinishStop},
		},
		// t3: frontend tool call suspends the run awaiting the client result.
		modelTurn{
			{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c2", Name: "frontend_lookup"}, Delta: `{"q":`},
			{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c2", Name: "frontend_lookup", Args: jsontext.Value(`{"q":"gohan"}`)}},
			{Finish: types.FinishToolUse},
		},
		// t4: tool patches the shared state the client state seeded.
		modelTurn{
			{Kind: types.DeltaToolArgs, ToolUse: &types.ToolUse{ID: "c3", Name: "set_count", Args: jsontext.Value(`{}`)}, Finish: types.FinishToolUse},
		},
		modelTurn{
			{Kind: types.DeltaText, Delta: "count set"},
			{Finish: types.FinishStop},
		},
	)

	// The client-state thread pre-exists the run, as it would after a
	// first exchange: state persistence refuses an unknown session.
	seedCtx := types.WithPrincipal(t.Context(), f.principal)
	if _, err := f.sessions.Append(seedCtx, "t4", 0,
		types.Message{ID: "u0", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "seed"}}}); err != nil {
		t.Fatalf("seed t4 session: %v", err)
	}

	// A second server over the same stores blocks every client state, so a
	// state-bearing input reduces to one RUN_ERROR frame on both transports.
	srvErr, err := NewServer(
		f.factory,
		WithEventLog(f.events),
		WithRuns(f.runs),
		WithCheckpoints(f.cps),
		WithSessionLog(f.sessions),
		WithPrincipal(f.principal),
		WithGuard(blockGuard{}),
	)
	if err != nil {
		t.Fatalf("guarded server: %v", err)
	}
	guarded := httptest.NewServer(srvErr.Handler())
	t.Cleanup(guarded.Close)
	blocked := RunAgentInput{
		ThreadID: "t5",
		RunID:    "r1",
		Messages: []Message{{ID: "u5", Role: RoleUser, Content: "blocked state"}},
		State:    json.RawMessage(`{"A":1}`),
	}

	url := wsURL(f.http.URL)
	inputs := []struct {
		name string
		in   RunAgentInput
	}{
		{"text", RunAgentInput{
			ThreadID: "t1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "plain text"}},
		}},
		{"tool-call", RunAgentInput{
			ThreadID: "t2",
			RunID:    "r1",
			Messages: []Message{{ID: "u2", Role: RoleUser, Content: "look up gohan"}},
		}},
		{"interrupt", RunAgentInput{
			ThreadID: "t3",
			RunID:    "r1",
			Messages: []Message{{ID: "u3", Role: RoleUser, Content: "suspend"}},
			Tools:    []Tool{{Name: "frontend_lookup", Description: "frontend lookup", Parameters: json.RawMessage(`{"type":"object"}`)}},
		}},
		{"client-state", RunAgentInput{
			ThreadID: "t4",
			RunID:    "r1",
			Messages: []Message{{ID: "u4", Role: RoleUser, Content: "set count"}},
			State:    json.RawMessage(`{"Count":7}`),
		}},
	}

	seen := map[EventType]int{}
	for _, tc := range inputs {
		t.Run(tc.name, func(t *testing.T) {
			sse := f.post(t, tc.in)
			requireFinished(t, sse)
			ws := wsReplay(t, url, tc.in)

			sseData := make([]json.RawMessage, len(sse))
			for i, fr := range sse {
				sseData[i] = fr.data
			}
			if len(sseData) != len(ws) {
				t.Fatalf("frame count SSE %d vs WS %d\nSSE: %s\nWS: %s",
					len(sseData), len(ws), dumpRaw(sseData), dumpRaw(ws))
			}
			for i := range sseData {
				var s, w any
				if err := json.Unmarshal(sseData[i], &s); err != nil {
					t.Fatalf("decode SSE frame %d: %v", i, err)
				}
				if err := json.Unmarshal(ws[i], &w); err != nil {
					t.Fatalf("decode WS frame %d: %v", i, err)
				}
				if !reflect.DeepEqual(s, w) {
					t.Fatalf("frame %d event JSON differs\nSSE: %s\nWS:  %s", i, sseData[i], ws[i])
				}
				seen[sse[i].typ]++
			}
		})
	}

	t.Run("run-error", func(t *testing.T) {
		sse := postAt(t, guarded.URL, blocked)
		ws := wsReplay(t, wsURL(guarded.URL), blocked)

		if len(sse) != 1 || sse[0].typ != TypeRunError {
			t.Fatalf("guarded SSE frames = %s, want one RUN_ERROR", dumpRaw(sseData(sse)))
		}
		if len(ws) != 1 {
			t.Fatalf("guarded WS frames = %s, want one RUN_ERROR", dumpRaw(ws))
		}
		var sr, wr RunError
		if err := json.Unmarshal(sse[0].data, &sr); err != nil {
			t.Fatalf("decode guarded SSE RUN_ERROR: %v", err)
		}
		if err := json.Unmarshal(ws[0], &wr); err != nil {
			t.Fatalf("decode guarded WS RUN_ERROR: %v", err)
		}
		if sr.Code != "guard" {
			t.Fatalf("guarded RUN_ERROR code = %s, want guard", sr.Code)
		}
		if !reflect.DeepEqual(sr, wr) {
			t.Fatalf("RUN_ERROR frames differ\nSSE: %s\nWS:  %s", sse[0].data, ws[0])
		}
		seen[TypeRunError]++
	})

	for _, typ := range []EventType{
		TypeRunStarted,
		TypeTextMessageStart, TypeTextMessageContent, TypeTextMessageEnd,
		TypeToolCallStart, TypeToolCallArgs, TypeToolCallEnd,
		TypeRunFinished, TypeStateDelta, TypeRunError,
	} {
		if seen[typ] == 0 {
			t.Fatalf("no %s frame captured across the four scenarios", typ)
		}
	}
}

// wsReplay sends one run input over the WebSocket transport and collects
// the text frames until the terminal event, a server close or the five
// second deadline.
func wsReplay(t *testing.T, url string, in RunAgentInput) []json.RawMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", url, err)
	}
	defer func() { _ = c.Close(websocket.StatusNormalClosure, "") }()

	payload, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal run input: %v", err)
	}
	if err := c.Write(ctx, websocket.MessageText, payload); err != nil {
		t.Fatalf("send run input: %v", err)
	}

	var frames []json.RawMessage
	for {
		typ, data, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("read frame %d: %v (deadline or close before RUN_FINISHED/RUN_ERROR)", len(frames), err)
		}
		if typ != websocket.MessageText {
			continue
		}
		var probe struct {
			Type EventType `json:"type"`
		}
		if err := json.Unmarshal(data, &probe); err != nil {
			t.Fatalf("decode ws frame %s: %v", data, err)
		}
		frames = append(frames, json.RawMessage(data))
		if probe.Type == TypeRunFinished || probe.Type == TypeRunError {
			return frames
		}
	}
}

// wsURL turns the httptest base URL into the WebSocket endpoint.
func wsURL(base string) string {
	return strings.Replace(base, "http", "ws", 1) + "/ws"
}

// dumpRaw renders one frame sequence for failure output.
func dumpRaw(frames []json.RawMessage) string {
	parts := make([]string, len(frames))
	for i, fr := range frames {
		parts[i] = string(fr)
	}
	return strings.Join(parts, ", ")
}

// sseData strips the ids from one SSE frame sequence.
func sseData(frames []sseFrame) []json.RawMessage {
	out := make([]json.RawMessage, len(frames))
	for i, fr := range frames {
		out[i] = fr.data
	}
	return out
}

// postAt posts one run input to an explicit server base URL, mirroring
// f.post for a server built over the same fixture.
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
