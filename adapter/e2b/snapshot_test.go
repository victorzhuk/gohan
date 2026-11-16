package e2b

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestSnapshotCreate(t *testing.T) {
	var mu sync.Mutex
	var controlCalls []string
	ctrl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		controlCalls = append(controlCalls, r.Method+" "+r.URL.Path)
		mu.Unlock()
		if r.Method != http.MethodPost || r.URL.Path != "/sandboxes/sb-1/snapshots" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "{}" {
			t.Errorf("body %q", body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"snapshotID":"snap-1:default","names":["snap-1"]}`))
	}))
	defer ctrl.Close()

	envd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/process.Process/Start" {
			t.Errorf("envd path %s", r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		writeStartResponse(t, w,
			connectEnvelope(0x00, `{"event":{"end":{"exitCode":0,"exited":true}}}`),
			connectEnvelope(0x02, `{"metadata":{}}`),
		)
	}))
	defer envd.Close()

	w := testWorkspace(t, ctrl, envd)
	ctx := context.Background()

	ref, err := w.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if ref != "snap-1:default" {
		t.Errorf("ref %q", ref)
	}

	if _, err := w.Exec(ctx, types.ExecRequest{Argv: []string{"true"}}); err != nil {
		t.Fatalf("Exec after snapshot: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(controlCalls) != 1 {
		t.Errorf("control-plane calls %v", controlCalls)
	}
}
