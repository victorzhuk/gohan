package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// healthModel replays the first scripted turn; once pause is reached it
// holds the run live on the gate so a test can act mid-flight, releasing
// on gate close or run-context end.
type healthModel struct {
	profile types.ModelProfile
	turns   []modelTurn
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

// healthFixture reuses the shared fixture wiring and carries only the
// client the health probes need.
type healthFixture struct {
	*fixture
	client *http.Client
}

func newHealthFixture(t *testing.T, model types.Model) *healthFixture {
	t.Helper()
	return &healthFixture{
		fixture: newFixture(t, model),
		client:  &http.Client{Timeout: 5 * time.Second},
	}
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
			turns:   []modelTurn{{{Kind: types.DeltaText, Delta: "hold"}, {Finish: types.FinishStop}}},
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
			turns:   []modelTurn{{{Kind: types.DeltaText, Delta: "hold"}, {Finish: types.FinishStop}}},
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
