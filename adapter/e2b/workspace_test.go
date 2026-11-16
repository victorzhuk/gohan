package e2b

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSetEnv(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	w := &workspace{c: newTestClient(t, srv), id: "sb-env"}
	ctx := context.Background()

	if err := w.SetEnv(ctx, map[string]string{"A": "1", "B": "2"}); err != nil {
		t.Fatalf("SetEnv: %v", err)
	}
	if err := w.SetEnv(ctx, map[string]string{"B": "3"}); err != nil {
		t.Fatalf("SetEnv: %v", err)
	}
	env := w.envSnapshot()
	if env["A"] != "1" || env["B"] != "3" || len(env) != 2 {
		t.Fatalf("env %+v", env)
	}
}

func TestClose(t *testing.T) {
	ctx := context.Background()
	kills := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete || r.URL.Path != "/sandboxes/sb-9" {
			t.Errorf("got %s %s", r.Method, r.URL.Path)
		}
		kills++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	w := &workspace{c: newTestClient(t, srv), id: "sb-9"}

	if err := w.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := w.Close(ctx); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if kills != 1 {
		t.Fatalf("kills %d", kills)
	}
}

func TestCloseAlreadyKilled(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	w := &workspace{c: newTestClient(t, srv), id: "sb-dead"}

	if err := w.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestSpikePending(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	w := &workspace{c: newTestClient(t, srv), id: "sb-x"}
	ctx := context.Background()

	if _, err := w.Exec(ctx, typesExecRequest()); !errors.Is(err, errSpikePending) {
		t.Fatalf("Exec: got %v", err)
	}
	if err := w.Put(ctx, "/p", nil); !errors.Is(err, errSpikePending) {
		t.Fatalf("Put: got %v", err)
	}
	if _, err := w.Get(ctx, "/p"); !errors.Is(err, errSpikePending) {
		t.Fatalf("Get: got %v", err)
	}
	if _, err := w.Snapshot(ctx); !errors.Is(err, errSpikePending) {
		t.Fatalf("Snapshot: got %v", err)
	}
}
