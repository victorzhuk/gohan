package httpapi_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/httpapi"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type modelTurn []types.ModelChunk

func textTurn(n int) modelTurn {
	turn := make(modelTurn, 0, n+1)
	for i := range n {
		turn = append(turn, types.ModelChunk{Kind: types.DeltaText, Delta: fmt.Sprintf("c%02d", i)})
	}
	turn = append(turn, types.ModelChunk{Finish: types.FinishStop})
	return turn
}

// scriptedModel replays one scripted turn per Generate call in call order.
type scriptedModel struct {
	mu      sync.Mutex
	profile types.ModelProfile
	turns   []modelTurn
	calls   int
}

func (m *scriptedModel) Profile() types.ModelProfile { return m.profile }

func (m *scriptedModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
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

// gatedModel pauses call i before chunk pause until gate i is released or
// the run context ends, so a test can act on the run while it is live.
type gatedModel struct {
	mu      sync.Mutex
	profile types.ModelProfile
	turns   []modelTurn
	calls   int
	pause   int
	gates   []chan struct{}
}

func (m *gatedModel) Profile() types.ModelProfile { return m.profile }

func (m *gatedModel) gateFor(call int) chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	for len(m.gates) <= call {
		m.gates = append(m.gates, make(chan struct{}))
	}
	return m.gates[call]
}

func (m *gatedModel) release(call int) {
	g := m.gateFor(call)
	select {
	case <-g:
	default:
		close(g)
	}
}

func (m *gatedModel) startedCalls() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.calls
}

func (m *gatedModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		m.mu.Lock()
		i := m.calls
		m.calls++
		m.mu.Unlock()
		if i >= len(m.turns) {
			yield(types.ModelChunk{}, errors.New("fixture: no scripted turns left"))
			return
		}
		gate := m.gateFor(i)
		for j, chunk := range m.turns[i] {
			if ctx.Err() != nil {
				return
			}
			if j == m.pause {
				select {
				case <-gate:
				case <-ctx.Done():
					return
				}
			}
			if !yield(chunk, nil) {
				return
			}
		}
	}
}

type fixture struct {
	sessions  *stores.MemorySessionLog
	runs      *stores.MemoryRuns
	events    *stores.MemoryEventLog
	cps       *stores.MemoryCheckpoints
	model     types.Model
	stack     *gohan.Stack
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

func newFixture(t *testing.T, model types.Model) *fixture {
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
		events: stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now)),
		cps:    stores.NewMemoryCheckpoints(),
		principal: types.Principal{
			Subject: "u1",
			Tenant:  "t1",
			Scopes: []string{
				types.ScopeSessionRead,
				types.ScopeSessionWrite,
				types.ScopeSessionHold,
				types.ScopeSessionControl,
			},
		},
	}
	f.model = model
	stack, err := gohan.Build(
		gohan.WithStores(stores.Stores{
			SessionLog:  f.sessions,
			Runs:        f.runs,
			EventLog:    f.events,
			Checkpoints: f.cps,
		}),
		gohan.WithModels(f.model),
		gohan.WithLimitBaseline(testRunLimits),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "chat"},
			Profile: model.Profile().Name,
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: append(append([]types.Message{}, in.History...), in.Input...)}, nil
			},
		}),
	)
	if err != nil {
		t.Fatalf("build stack: %v", err)
	}
	f.stack = stack
	auth := func(*http.Request) (httpapi.AuthPrincipal, httpapi.AuthCredential, error) {
		return f.principal, httpapi.AuthCredential{}, nil
	}
	f.http = httptest.NewServer(httpapi.NewHandler(stack, auth))
	t.Cleanup(f.http.Close)
	return f
}

func sendBody(text string) map[string]any {
	return map[string]any{
		"flow": "chat",
		"message": map[string]any{
			"role":   "user",
			"blocks": []map[string]any{{"type": "text", "text": text}},
		},
	}
}

func (f *fixture) do(t *testing.T, req *http.Request) *http.Response {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	return res
}

func (f *fixture) postRun(t *testing.T, session, query string, body map[string]any, hdr map[string]string) *http.Response {
	t.Helper()
	buf, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal run body: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, f.http.URL+"/sessions/"+session+"/runs"+query, bytes.NewReader(buf))
	if err != nil {
		t.Fatalf("new run request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	return f.do(t, req)
}

func (f *fixture) doJSON(t *testing.T, method, path string, body any) *http.Response {
	t.Helper()
	var rd io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal %s body: %v", path, err)
		}
		rd = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, f.http.URL+path, rd)
	if err != nil {
		t.Fatalf("new %s request: %v", method, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return f.do(t, req)
}

func (f *fixture) getEvents(t *testing.T, runID, lastEventID, query string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, f.http.URL+"/runs/"+runID+"/events"+query, nil)
	if err != nil {
		t.Fatalf("new events request: %v", err)
	}
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	return f.do(t, req)
}

func bodySnippet(t *testing.T, res *http.Response) string {
	t.Helper()
	buf, err := io.ReadAll(io.LimitReader(res.Body, 512))
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	return string(buf)
}

// expectStatus fatals with the decoded response body spread over lines so
// a rejected request shape is readable in the failure output.
func expectStatus(t *testing.T, res *http.Response, want int) {
	t.Helper()
	if res.StatusCode == want {
		return
	}
	buf, err := io.ReadAll(io.LimitReader(res.Body, 2048))
	if err != nil {
		t.Fatalf("status = %d, want %d; body unreadable: %v", res.StatusCode, want, err)
	}
	var pretty bytes.Buffer
	if jerr := json.Indent(&pretty, buf, "", "  "); jerr != nil {
		pretty.Reset()
		_, _ = pretty.Write(buf)
	}
	t.Fatalf("status = %d, want %d\nbody:\n%s", res.StatusCode, want, pretty.String())
}

// expectProblemStatus fatals with the problem detail on its own line so the
// rejected request shape stays readable in compressed output.
func expectProblemStatus(t *testing.T, res *http.Response, want int) {
	t.Helper()
	if res.StatusCode == want {
		return
	}
	var p struct {
		Code   string `json:"code"`
		Title  string `json:"title"`
		Detail string `json:"detail"`
	}
	_ = json.NewDecoder(res.Body).Decode(&p)
	t.Fatalf("status = %d, want %d\ncode: %s\ntitle: %s\ndetail: %s", res.StatusCode, want, p.Code, p.Title, p.Detail)
}

// sseFrame is one decoded SSE id/event/data triple.
type sseFrame struct {
	id   int64
	typ  string
	data string
}

func scanSSE(t *testing.T, r io.Reader, sink func(sseFrame) bool) {
	t.Helper()
	sc := bufio.NewScanner(r)
	var cur sseFrame
	open := false
	flush := func() bool {
		if !open {
			return true
		}
		open = false
		return sink(cur)
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "id:"):
			n, err := strconv.ParseInt(strings.TrimSpace(line[3:]), 10, 64)
			if err != nil {
				t.Errorf("bad sse id %q: %v", line, err)
				return
			}
			cur.id = n
			open = true
		case strings.HasPrefix(line, "event:"):
			cur.typ = strings.TrimSpace(line[6:])
			open = true
		case strings.HasPrefix(line, "data:"):
			cur.data = strings.TrimSpace(line[5:])
			open = true
		case line == "":
			if !flush() {
				return
			}
		}
	}
	flush()
}

func isTerminal(typ string) bool {
	switch typ {
	case "Done", "Suspended", "TerminalError":
		return true
	}
	return false
}

// liveStream decodes one open SSE stream in the background so a test can
// observe partial progress while the body stays open.
type liveStream struct {
	t      *testing.T
	mu     sync.Mutex
	frames []sseFrame
	closed chan struct{}
}

func readLive(t *testing.T, res *http.Response) *liveStream {
	t.Helper()
	ls := &liveStream{t: t, closed: make(chan struct{})}
	go func() {
		defer close(ls.closed)
		scanSSE(t, res.Body, func(fr sseFrame) bool {
			ls.mu.Lock()
			ls.frames = append(ls.frames, fr)
			ls.mu.Unlock()
			return !isTerminal(fr.typ)
		})
	}()
	return ls
}

func (ls *liveStream) snapshot() []sseFrame {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	return append([]sseFrame(nil), ls.frames...)
}

func (ls *liveStream) waitID(t *testing.T, id int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, fr := range ls.snapshot() {
			if fr.id == id {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no frame with id %d within 2s; have %d frames", id, len(ls.snapshot()))
}

func (ls *liveStream) join(t *testing.T, bound time.Duration) {
	t.Helper()
	select {
	case <-ls.closed:
	case <-time.After(bound):
		t.Fatalf("stream still open after %s", bound)
	}
}

type frameData struct {
	Type      string `json:"type"`
	Seq       int64  `json:"seq"`
	RunID     string `json:"run_id"`
	SessionID string `json:"session_id"`
}

func framesRunID(t *testing.T, frames []sseFrame) string {
	t.Helper()
	for _, fr := range frames {
		var d frameData
		if err := json.Unmarshal([]byte(fr.data), &d); err != nil {
			continue
		}
		if d.RunID != "" {
			return d.RunID
		}
	}
	return ""
}

func pollUntil(t *testing.T, bound time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(bound)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s: %s", bound, what)
}

func decodeProblem(t *testing.T, res *http.Response) (code, typ string) {
	t.Helper()
	var p struct {
		Type string `json:"type"`
		Code string `json:"code"`
	}
	if err := json.NewDecoder(res.Body).Decode(&p); err != nil {
		t.Fatalf("decode problem body: %v", err)
	}
	return p.Code, p.Type
}

func assertProblem(t *testing.T, res *http.Response, status int, code string) {
	t.Helper()
	if res.StatusCode != status {
		t.Fatalf("status = %d, want %d (body %q)", res.StatusCode, status, bodySnippet(t, res))
	}
	if ct := res.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("content type = %q, want application/problem+json", ct)
	}
	gotCode, gotType := decodeProblem(t, res)
	if gotCode != code {
		t.Fatalf("problem code = %q, want %q", gotCode, code)
	}
	if wantType := "https://gohan.dev/problems/" + code; gotType != wantType {
		t.Fatalf("problem type = %q, want %q", gotType, wantType)
	}
}
