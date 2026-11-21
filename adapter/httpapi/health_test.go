package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/httpapi"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// healthTurn is one scripted model call: the chunks it streams in order.
type healthTurn []types.ModelChunk

// healthModel replays the first scripted turn; once pause is reached it
// holds the run live on the gate so a test can act mid-flight, releasing
// on gate close or run-context end.
type healthModel struct {
	profile types.ModelProfile
	turns   []healthTurn
	pause   int
	gate    chan struct{}
}

func (m *healthModel) Profile() types.ModelProfile { return m.profile }

func (m *healthModel) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		for i, chunk := range m.turns[0] {
			if ctx.Err() != nil {
				return
			}
			if m.gate != nil && i == m.pause {
				select {
				case <-m.gate:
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

type healthFixture struct {
	sessions  *stores.MemorySessionLog
	runs      *stores.MemoryRuns
	events    *stores.MemoryEventLog
	cps       *stores.MemoryCheckpoints
	stack     *gohan.Stack
	http      *httptest.Server
	client    *http.Client
	principal types.Principal
}

func newHealthFixture(t *testing.T, model types.Model) *healthFixture {
	t.Helper()
	f := &healthFixture{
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
	stack, err := gohan.Build(
		gohan.WithStores(stores.Stores{
			SessionLog:  f.sessions,
			Runs:        f.runs,
			EventLog:    f.events,
			Checkpoints: f.cps,
		}),
		gohan.WithModels(model),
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
	f.http = httptest.NewServer(httpapi.NewHandler(stack, func(*http.Request) (httpapi.AuthPrincipal, httpapi.AuthCredential, error) {
		return f.principal, httpapi.AuthCredential{}, nil
	}))
	t.Cleanup(f.http.Close)
	f.client = &http.Client{Timeout: 5 * time.Second}
	return f
}

type healthCheckBody struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type healthReport struct {
	Ready  bool                       `json:"ready"`
	Checks map[string]healthCheckBody `json:"checks"`
}

type healthOKBody struct {
	Status string `json:"status"`
}

func healthDo(t *testing.T, f *healthFixture, method, path, body string) (int, string) {
	t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, f.http.URL+path, rdr)
	if err != nil {
		t.Fatalf("build %s %s: %v", method, path, err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s body: %v", method, path, err)
	}
	return resp.StatusCode, string(raw)
}

func TestHealth(t *testing.T) {
	t.Run("runtime.readyz-false-on-schema-skew", func(t *testing.T) {
		model := &healthModel{
			profile: types.ModelProfile{Name: "native"},
			turns:   []healthTurn{{{Kind: types.DeltaText, Delta: "hold"}, {Finish: types.FinishStop}}},
		}
		f := newHealthFixture(t, model)
		f.stack.RegisterHealthProbe("postgres", func(context.Context) error {
			return types.ErrSchemaTooOld
		})

		code, body := healthDo(t, f, http.MethodGet, "/readyz", "")
		if code != http.StatusServiceUnavailable {
			t.Fatalf("GET /readyz = %d, want 503; body: %s", code, body)
		}
		var rep healthReport
		if err := json.Unmarshal([]byte(body), &rep); err != nil {
			t.Fatalf("decode readyz body %q: %v", body, err)
		}
		if rep.Ready {
			t.Error("ready = true on schema skew, want false")
		}
		pg, ok := rep.Checks["postgres"]
		if !ok {
			t.Fatal("readyz body has no postgres check")
		}
		if pg.OK {
			t.Error("postgres check ok = true on schema skew, want false")
		}
		if !strings.Contains(pg.Detail, "schema older than this release supports") {
			t.Errorf("postgres detail %q does not name ErrSchemaTooOld", pg.Detail)
		}

		code, body = healthDo(t, f, http.MethodGet, "/healthz", "")
		if code != http.StatusOK {
			t.Fatalf("GET /healthz = %d, want 200; body: %s", code, body)
		}
	})

	t.Run("runtime.readyz-false-during-shutdown", func(t *testing.T) {
		model := &healthModel{
			profile: types.ModelProfile{Name: "native"},
			turns:   []healthTurn{{{Kind: types.DeltaText, Delta: "hold"}, {Finish: types.FinishStop}}},
			pause:   1,
			gate:    make(chan struct{}),
		}
		f := newHealthFixture(t, model)
		release := sync.OnceFunc(func() { close(model.gate) })
		t.Cleanup(release)

		code, body := healthDo(t, f, http.MethodPost, "/sessions/s1/runs?mode=background",
			`{"flow":"chat","message":{"role":"user","blocks":[{"type":"text","text":"hold"}]}}`)
		if code != http.StatusAccepted {
			t.Fatalf("POST /sessions/s1/runs?mode=background = %d, want 202; body: %s", code, body)
		}

		liveDeadline := time.Now().Add(2 * time.Second)
		for {
			_, err := f.runs.RunForSession(context.Background(), "s1")
			if err == nil {
				break
			}
			if time.Now().After(liveDeadline) {
				t.Fatalf("run never went live: %v", err)
			}
			time.Sleep(10 * time.Millisecond)
		}

		shutdownErr := make(chan error, 1)
		go func() { shutdownErr <- f.stack.Shutdown(context.Background()) }()

		var rep healthReport
		var lastBody string
		readyDeadline := time.Now().Add(2 * time.Second)
		for {
			code, body := healthDo(t, f, http.MethodGet, "/readyz", "")
			if code == http.StatusServiceUnavailable {
				if err := json.Unmarshal([]byte(body), &rep); err != nil {
					t.Fatalf("decode readyz body %q: %v", body, err)
				}
				if !rep.Ready && !rep.Checks["shutdown"].OK {
					break
				}
				lastBody = body
			} else {
				lastBody = fmt.Sprintf("%d: %s", code, body)
			}
			if time.Now().After(readyDeadline) {
				t.Fatalf("readyz never reported shutdown not ok; last body: %s", lastBody)
			}
			time.Sleep(10 * time.Millisecond)
		}

		code, body = healthDo(t, f, http.MethodGet, "/healthz", "")
		if code != http.StatusOK {
			t.Fatalf("GET /healthz = %d, want 200 during shutdown; body: %s", code, body)
		}
		var ok healthOKBody
		if err := json.Unmarshal([]byte(body), &ok); err != nil {
			t.Fatalf("decode healthz body %q: %v", body, err)
		}
		if ok.Status != "ok" {
			t.Errorf("healthz status = %q, want ok", ok.Status)
		}

		release()

		if err := <-shutdownErr; err != nil {
			t.Fatalf("shutdown: %v", err)
		}
	})
}
