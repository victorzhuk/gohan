package e2b

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestResources(t *testing.T) {
	ctx := context.Background()

	t.Run("enumerate filters and pages", func(t *testing.T) {
		var queries []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/sandboxes" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			queries = append(queries, r.URL.RawQuery)
			page := struct {
				Sandboxes []sandboxRow `json:"sandboxes"`
				NextToken string       `json:"nextToken"`
			}{}
			state := r.URL.Query().Get("state")
			token := r.URL.Query().Get("nextToken")
			switch {
			case state == "running" && token == "":
				page.Sandboxes = []sandboxRow{
					{SandboxID: "g-1", State: "running", Metadata: map[string]string{metadataAdapterKey: metadataAdapterValue}},
					{SandboxID: "o-1", State: "running", Metadata: map[string]string{"other": "row"}},
				}
				page.NextToken = "t1"
			case state == "running" && token == "t1":
				page.Sandboxes = []sandboxRow{
					{SandboxID: "g-2", State: "running", Metadata: map[string]string{metadataAdapterKey: metadataAdapterValue}},
				}
			case state == "paused":
				page.Sandboxes = []sandboxRow{
					{SandboxID: "g-3", State: "paused", Metadata: map[string]string{metadataAdapterKey: metadataAdapterValue}},
				}
			default:
				t.Errorf("unexpected query %q", r.URL.RawQuery)
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(page); err != nil {
				t.Errorf("encode: %v", err)
			}
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{apiKey: "k", apiURL: srv.URL}, c: newTestClient(t, srv)}

		refs, err := s.Enumerate(ctx)
		if err != nil {
			t.Fatalf("Enumerate: %v", err)
		}
		want := []types.WorkspaceRef{
			sandboxRefPrefix + "g-1",
			sandboxRefPrefix + "g-2",
			sandboxRefPrefix + "g-3",
		}
		if fmt.Sprint(refs) != fmt.Sprint(want) {
			t.Fatalf("got %v", refs)
		}
		wantQueries := []string{"limit=100&state=running", "limit=100&nextToken=t1&state=running", "limit=100&state=paused"}
		if fmt.Sprint(queries) != fmt.Sprint(wantQueries) {
			t.Fatalf("queries %v", queries)
		}
	})

	t.Run("close by ref", func(t *testing.T) {
		kills := 0
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.URL.Path != "/sandboxes/g-1" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			kills++
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{apiKey: "k", apiURL: srv.URL}, c: newTestClient(t, srv)}

		if err := s.CloseByRef(ctx, types.WorkspaceRef(sandboxRefPrefix+"g-1")); err != nil {
			t.Fatalf("CloseByRef: %v", err)
		}
		if kills != 1 {
			t.Fatalf("kills %d", kills)
		}

		if err := s.CloseByRef(ctx, "bare-id"); !errors.Is(err, ErrUnknownRef) {
			t.Fatalf("got %v", err)
		}
		if kills != 1 {
			t.Fatalf("kills %d", kills)
		}
	})

	t.Run("close already killed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{apiKey: "k", apiURL: srv.URL}, c: newTestClient(t, srv)}

		if err := s.CloseByRef(ctx, types.WorkspaceRef(sandboxRefPrefix+"gone")); err != nil {
			t.Fatalf("CloseByRef: %v", err)
		}
	})
}
