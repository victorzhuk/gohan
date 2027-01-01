package agui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestScenariosBoundary(t *testing.T) {
	t.Run("agui.host-authentication-boundary", func(t *testing.T) {
		t.Parallel()

		var builds atomic.Int32
		events := stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(time.Now))
		runs := stores.NewMemoryRuns(
			stores.WithMemoryRunClock(time.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		)
		srv, err := NewServer(
			func([]types.Tool) (gohan.Conversation, error) {
				builds.Add(1)
				return nil, errors.New("fixture: handler must not be reached")
			},
			WithEventLog(events),
			WithRuns(runs),
			WithCheckpoints(stores.NewMemoryCheckpoints()),
			WithPrincipal(types.Principal{Subject: "u1", Tenant: "t1"}),
		)
		if err != nil {
			t.Fatalf("new server: %v", err)
		}
		host := func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") == "" {
					http.Error(w, "unauthenticated", http.StatusUnauthorized)
					return
				}
				next.ServeHTTP(w, r)
			})
		}
		ts := httptest.NewServer(host(srv.Handler()))
		t.Cleanup(ts.Close)

		body, err := json.Marshal(RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "hello"}},
		})
		if err != nil {
			t.Fatalf("marshal run input: %v", err)
		}
		req, err := http.NewRequest(http.MethodPost, ts.URL+"/run", bytes.NewReader(body))
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if err != nil {
			t.Fatalf("POST /run: %v", err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("POST /run status = %d, want 401 from host middleware", res.StatusCode)
		}

		if got := builds.Load(); got != 0 {
			t.Fatalf("conversation factory called %d times, want 0", got)
		}
		ctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "t1"})
		if _, err := runs.ByOperation(ctx, "t1", operationKey(RunAgentInput{ThreadID: "s1", RunID: "r1"})); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("runs.ByOperation err = %v, want ErrRunNotFound", err)
		}
		if evs := readEvents(t, ctx, events, "r1"); len(evs) != 0 {
			t.Fatalf("events recorded without a run: %d events", len(evs))
		}
	})

	t.Run("agui.server-principal-scope", func(t *testing.T) {
		t.Parallel()

		f := newFixture(t,
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			modelTurn{{Kind: types.DeltaText, Delta: "one"}, {Finish: types.FinishStop}},
			modelTurn{{Kind: types.DeltaText, Delta: "two"}, {Finish: types.FinishStop}},
		)
		caller := types.Principal{Subject: "caller", Tenant: "t2"}
		host := func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(types.WithPrincipal(r.Context(), caller)))
			})
		}
		gated := httptest.NewServer(host(f.server.Handler()))
		t.Cleanup(gated.Close)

		run := func(thread string) {
			t.Helper()
			frames := postAt(t, gated.URL, RunAgentInput{
				ThreadID: thread,
				RunID:    "r1",
				Messages: []Message{{ID: "u1", Role: RoleUser, Content: "hello"}},
			})
			requireFinished(t, frames)
		}
		run("s1")
		run("s2")

		sctx := types.WithPrincipal(t.Context(), f.principal)
		for _, thread := range []string{"s1", "s2"} {
			key := operationKey(RunAgentInput{ThreadID: thread, RunID: "r1"})
			if _, err := f.runs.ByOperation(sctx, f.principal.Tenant, key); err != nil {
				t.Fatalf("run %s not recorded for the server principal: %v", thread, err)
			}
			if _, err := f.runs.ByOperation(sctx, caller.Tenant, key); !errors.Is(err, stores.ErrRunNotFound) {
				t.Fatalf("run %s recorded under the injected principal: %v", thread, err)
			}
			if _, err := f.sessions.Load(sctx, thread); err != nil {
				t.Fatalf("session %s not owned by the server principal: %v", thread, err)
			}
			ictx := types.WithPrincipal(t.Context(), caller)
			if _, err := f.sessions.Load(ictx, thread); !errors.Is(err, types.ErrSessionForbidden) {
				t.Fatalf("session %s under injected principal err = %v, want ErrSessionForbidden", thread, err)
			}
		}
	})

	t.Run("frontend-tool-admission", func(t *testing.T) {
		t.Parallel()

		vault, err := gohan.NewTool[struct{}, string]("vault_read", "reads private run data",
			func(context.Context, struct{}) (string, error) {
				return "", errors.New("fixture: private tool must not run")
			},
			gohan.WithPrivateRead(),
			gohan.WithEffect(types.ReadOnly),
		)
		if err != nil {
			t.Fatalf("build vault tool: %v", err)
		}
		f := newFixtureWithTools(t,
			types.ModelProfile{Name: "native", Caps: types.Caps{Tools: true}},
			[]types.Tool{vault},
			modelTurn{{Kind: types.DeltaText, Delta: "admitted"}, {Finish: types.FinishStop}},
		)
		decl := []Tool{{Name: "ui_tool", Parameters: json.RawMessage(`{"type":"object"}`)}}

		refused := postAt(t, f.http.URL, RunAgentInput{
			ThreadID: "s1",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "read it"}},
			Tools:    decl,
		})
		if len(refused) != 1 || refused[0].typ != TypeRunError {
			t.Fatalf("refusal stream = %v, want exactly one RUN_ERROR", streamDump(refused))
		}
		ctx := types.WithPrincipal(t.Context(), f.principal)
		if _, err := f.runs.ByOperation(ctx, f.principal.Tenant, operationKey(RunAgentInput{ThreadID: "s1", RunID: "r1"})); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("refused run recorded: %v", err)
		}
		if got := f.model.(*modelFunc).calls; got != 0 {
			t.Fatalf("model calls at refusal = %d, want 0", got)
		}

		admitting, err := NewServer(
			f.factory,
			WithEventLog(f.events),
			WithRuns(f.runs),
			WithCheckpoints(f.cps),
			WithSessionLog(f.sessions),
			WithPrincipal(f.principal),
			WithFrontendToolOptions("ui_tool", WithFrontendExfil(false)),
		)
		if err != nil {
			t.Fatalf("new admitting server: %v", err)
		}
		ts := httptest.NewServer(admitting.Handler())
		t.Cleanup(ts.Close)
		requireFinished(t, postAt(t, ts.URL, RunAgentInput{
			ThreadID: "s2",
			RunID:    "r1",
			Messages: []Message{{ID: "u1", Role: RoleUser, Content: "read it"}},
			Tools:    decl,
		}))
	})
}
