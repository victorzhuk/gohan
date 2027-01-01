package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/httpapi"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestHTTPScenarios(t *testing.T) {
	t.Run("interop.http-send-stream-reattach", func(t *testing.T) {
		model := &gatedModel{
			profile: types.ModelProfile{Name: "native"},
			turns:   []modelTurn{textTurn(25)},
			pause:   17,
		}
		f := newFixture(t, model)
		t.Cleanup(func() { model.release(0) })

		res := f.postRun(t, "s1", "?mode=stream", sendBody("long answer"), nil)
		expectProblemStatus(t, res, http.StatusOK)
		first := readLive(t, res)
		first.waitID(t, 17)
		runID := framesRunID(t, first.snapshot())
		if runID == "" {
			run, err := f.runs.RunForSession(context.Background(), "s1")
			if err != nil {
				t.Fatalf("resolve run id: %v", err)
			}
			runID = run.RunID
		}
		if err := res.Body.Close(); err != nil {
			t.Fatalf("close first stream: %v", err)
		}
		first.join(t, 2*time.Second)

		reattachRes := f.getEvents(t, runID, "17", "")
		expectStatus(t, reattachRes, http.StatusOK)
		reattach := readLive(t, reattachRes)
		model.release(0)
		reattach.join(t, 5*time.Second)
		frames := reattach.snapshot()
		if len(frames) == 0 || frames[0].id != 18 {
			t.Fatalf("reattach first id = %v, want 18 (%d frames)", firstID(frames), len(frames))
		}
		for i := 1; i < len(frames); i++ {
			if frames[i].id != frames[i-1].id+1 {
				t.Fatalf("reattach ids not contiguous: %d follows %d", frames[i].id, frames[i-1].id)
			}
		}
		if typ := frames[len(frames)-1].typ; !isTerminal(typ) {
			t.Fatalf("reattach last frame = %s, want a terminal event", typ)
		}

		replayRes := f.getEvents(t, runID, "17", "?after=5")
		expectStatus(t, replayRes, http.StatusOK)
		replay := readLive(t, replayRes)
		replay.join(t, 5*time.Second)
		replayed := replay.snapshot()
		if len(replayed) == 0 || replayed[0].id != 18 {
			t.Fatalf("after=5 with Last-Event-ID 17 first id = %v, want 18 (%d frames)", firstID(replayed), len(replayed))
		}
		if err := replayRes.Body.Close(); err != nil {
			t.Fatalf("close replay stream: %v", err)
		}
	})

	t.Run("interop.http-multitask-header", func(t *testing.T) {
		model := &gatedModel{
			profile: types.ModelProfile{Name: "native"},
			turns:   []modelTurn{textTurn(3), textTurn(3), textTurn(3)},
			pause:   0,
		}
		f := newFixture(t, model)
		t.Cleanup(func() { model.release(0); model.release(1); model.release(2) })

		res := f.postRun(t, "s2", "?mode=background", sendBody("first"), nil)
		expectProblemStatus(t, res, http.StatusAccepted)
		var first struct {
			RunID     string `json:"run_id"`
			SessionID string `json:"session_id"`
		}
		if err := json.NewDecoder(res.Body).Decode(&first); err != nil {
			t.Fatalf("decode background acceptance: %v", err)
		}
		if first.RunID == "" {
			t.Fatal("background acceptance carries no run_id")
		}

		pollUntil(t, 2*time.Second, "a live run on s2", func() bool {
			run, err := f.runs.RunForSession(context.Background(), "s2")
			return err == nil && run.State == stores.Running
		})

		steer := f.postRun(t, "s2", "", sendBody("steer: focus"), map[string]string{"X-Gohan-Multitask": "steer"})
		expectStatus(t, steer, http.StatusAccepted)
		var steered struct {
			RunID string `json:"run_id"`
		}
		if err := json.NewDecoder(steer.Body).Decode(&steered); err != nil {
			t.Fatalf("decode steer acceptance: %v", err)
		}
		if steered.RunID != first.RunID {
			t.Fatalf("steer run_id = %q, want the live run %q", steered.RunID, first.RunID)
		}

		model.release(0)
		pollUntil(t, 2*time.Second, "the steered turn to start", func() bool {
			return model.startedCalls() >= 2
		})

		again := f.postRun(t, "s2", "", sendBody("third"), nil)
		assertProblem(t, again, http.StatusConflict, "gohan.run_active")
		ra, err := strconv.Atoi(again.Header.Get("Retry-After"))
		if err != nil || ra < 1 {
			t.Fatalf("Retry-After = %q, want an integer >= 1", again.Header.Get("Retry-After"))
		}

		model.release(1)
		pollUntil(t, 2*time.Second, "the live run to finish", func() bool {
			run, err := f.runs.ByID(context.Background(), first.RunID)
			return err == nil && (run.State == stores.Finished || run.State == stores.Failed)
		})
	})

	t.Run("interop.cancel-run-fenced", func(t *testing.T) {
		model := &gatedModel{
			profile: types.ModelProfile{Name: "native"},
			turns:   []modelTurn{textTurn(1), textTurn(3)},
			pause:   0,
		}
		f := newFixture(t, model)
		t.Cleanup(func() { model.release(0); model.release(1) })

		firstRes := f.postRun(t, "sc", "?mode=background", sendBody("first"), nil)
		expectProblemStatus(t, firstRes, http.StatusAccepted)
		var first struct {
			RunID string `json:"run_id"`
		}
		if err := json.NewDecoder(firstRes.Body).Decode(&first); err != nil {
			t.Fatalf("decode first acceptance: %v", err)
		}
		model.release(0)
		pollUntil(t, 2*time.Second, "r1 finished", func() bool {
			run, err := f.runs.ByID(context.Background(), first.RunID)
			return err == nil && run.State == stores.Finished
		})

		secondRes := f.postRun(t, "sc", "?mode=background", sendBody("second"), nil)
		expectProblemStatus(t, secondRes, http.StatusAccepted)
		var second struct {
			RunID string `json:"run_id"`
		}
		if err := json.NewDecoder(secondRes.Body).Decode(&second); err != nil {
			t.Fatalf("decode second acceptance: %v", err)
		}
		pollUntil(t, 2*time.Second, "r2 running", func() bool {
			run, err := f.runs.ByID(context.Background(), second.RunID)
			return err == nil && run.State == stores.Running
		})

		cancel := f.doJSON(t, http.MethodPost, "/runs/"+first.RunID+"/cancel", nil)
		defer func() { _ = cancel.Body.Close() }()
		if cancel.StatusCode != http.StatusConflict {
			t.Fatalf("cancel finished run status = %d, want 409; body %q", cancel.StatusCode, bodySnippet(t, cancel))
		}
		live, err := f.runs.RunForSession(context.Background(), "sc")
		if err != nil || live.RunID != second.RunID || live.State != stores.Running {
			t.Fatalf("successor after cancel = (%+v, %v), want r2 %s still running", live, err, second.RunID)
		}
	})

	t.Run("interop.http-problem-json", func(t *testing.T) {
		model := &scriptedModel{
			profile: types.ModelProfile{Name: "native"},
			turns:   []modelTurn{textTurn(2)},
		}
		f := newFixture(t, model)

		res := f.postRun(t, "s3", "", sendBody("held"), nil)
		expectProblemStatus(t, res, http.StatusOK)
		var done struct {
			RunID     string `json:"run_id"`
			SessionID string `json:"session_id"`
		}
		if err := json.NewDecoder(res.Body).Decode(&done); err != nil {
			t.Fatalf("decode run result: %v", err)
		}
		if done.RunID == "" || done.SessionID == "" {
			t.Fatalf("run result incomplete: %+v", done)
		}

		hold := f.doJSON(t, http.MethodPut, "/sessions/s3/hold", map[string]any{"hold_id": "case-42"})
		if hold.StatusCode < 200 || hold.StatusCode > 299 {
			buf := bodySnippet(t, hold)
			t.Fatalf("set hold status = %d, want success\nbody:\n%s", hold.StatusCode, buf)
		}

		del := f.doJSON(t, http.MethodDelete, "/sessions/s3", nil)
		assertProblem(t, del, http.StatusConflict, "gohan.session_held")
	})

	t.Run("identity.http-authenticator-required", func(t *testing.T) {
		model := &scriptedModel{
			profile: types.ModelProfile{Name: "native"},
			turns:   []modelTurn{textTurn(1)},
		}
		f := newFixture(t, model)

		func() {
			defer func() {
				if recover() == nil {
					t.Error("NewHandler with a nil authenticator did not panic")
				}
			}()
			httpapi.NewHandler(f.stack, nil)
		}()

		denied := func(*http.Request) (httpapi.AuthPrincipal, httpapi.AuthCredential, error) {
			return httpapi.AuthPrincipal{}, httpapi.AuthCredential{}, errors.New("fixture: denied")
		}
		srv := httptest.NewServer(httpapi.NewHandler(f.stack, denied))
		t.Cleanup(srv.Close)

		var probes int32
		f.stack.RegisterHealthProbe("identity-probe", func(context.Context) error {
			atomic.AddInt32(&probes, 1)
			return nil
		})

		req, err := http.NewRequest(http.MethodGet, srv.URL+"/healthz", nil)
		if err != nil {
			t.Fatalf("new healthz request: %v", err)
		}
		client := &http.Client{Timeout: 5 * time.Second}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET /healthz: %v", err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("healthz status = %d, want 401 (body %q)", res.StatusCode, bodySnippet(t, res))
		}
		if ct := res.Header.Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("content type = %q, want application/problem+json", ct)
		}
		code, _ := decodeProblem(t, res)
		if code != "gohan.no_principal" {
			t.Fatalf("problem code = %q, want gohan.no_principal", code)
		}
		if n := atomic.LoadInt32(&probes); n != 0 {
			t.Fatalf("health probe ran %d times behind a rejected request, want 0", n)
		}
	})

	t.Run("identity.http-auth-infrastructure-error", func(t *testing.T) {
		model := &scriptedModel{
			profile: types.ModelProfile{Name: "native"},
			turns:   []modelTurn{textTurn(1)},
		}
		f := newFixture(t, model)

		down := func(*http.Request) (httpapi.AuthPrincipal, httpapi.AuthCredential, error) {
			return httpapi.AuthPrincipal{}, httpapi.AuthCredential{},
				fmt.Errorf("fixture: backend down: %w", httpapi.ErrAuthUnavailable)
		}
		srv := httptest.NewServer(httpapi.NewHandler(f.stack, down))
		t.Cleanup(srv.Close)

		var probes int32
		f.stack.RegisterHealthProbe("auth-infra-probe", func(context.Context) error {
			atomic.AddInt32(&probes, 1)
			return nil
		})

		req, err := http.NewRequest(http.MethodGet, srv.URL+"/healthz", nil)
		if err != nil {
			t.Fatalf("new healthz request: %v", err)
		}
		client := &http.Client{Timeout: 5 * time.Second}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("GET /healthz: %v", err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("healthz status = %d, want 503 (body %q)", res.StatusCode, bodySnippet(t, res))
		}
		body := bodySnippet(t, res)
		if strings.Contains(body, "backend down") {
			t.Fatalf("healthz body leaks the authenticator cause: %s", body)
		}
		var p struct {
			Code   string `json:"code"`
			Detail string `json:"detail"`
		}
		if err := json.Unmarshal([]byte(body), &p); err != nil {
			t.Fatalf("decode problem body: %v", err)
		}
		if p.Code != "gohan.authenticator_unavailable" {
			t.Fatalf("problem code = %q, want gohan.authenticator_unavailable", p.Code)
		}
		if p.Detail != "authentication is temporarily unavailable" {
			t.Fatalf("problem detail = %q, want authentication is temporarily unavailable", p.Detail)
		}
		if ct := res.Header.Get("Content-Type"); ct != "application/problem+json" {
			t.Fatalf("content type = %q, want application/problem+json", ct)
		}
		if n := atomic.LoadInt32(&probes); n != 0 {
			t.Fatalf("health probe ran %d times behind a rejected request, want 0", n)
		}
	})
}

func firstID(frames []sseFrame) string {
	if len(frames) == 0 {
		return "<none>"
	}
	return strconv.FormatInt(frames[0].id, 10)
}
