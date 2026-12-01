package e2b

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestOpen(t *testing.T) {
	ctx := context.Background()

	t.Run("zero policy deny all", func(t *testing.T) {
		var gotReq createRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v2/sandboxes" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(`{"sandboxID":"sb-open"}`)); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{template: "tpl"}, c: newTestClient(t, srv)}

		w, err := s.Open(ctx, "", types.SandboxPolicy{})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if gotReq.TemplateID != "tpl" {
			t.Fatalf("templateID %q", gotReq.TemplateID)
		}
		if gotReq.Metadata[metadataAdapterKey] != metadataAdapterValue {
			t.Fatalf("metadata %+v", gotReq.Metadata)
		}
		if gotReq.AllowInternetAccess == nil || *gotReq.AllowInternetAccess {
			t.Fatalf("allow_internet_access %+v", gotReq.AllowInternetAccess)
		}
		res, ok := w.(types.WorkspaceResource)
		if !ok {
			t.Fatalf("Open returned %T without WorkspaceResource", w)
		}
		if got, want := res.ResourceRef(), types.WorkspaceRef(sandboxRefPrefix+"sb-open"); got != want {
			t.Fatalf("ResourceRef %q, want %q", got, want)
		}
	})

	t.Run("non-empty allow sends allowOut", func(t *testing.T) {
		var gotReq createRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(`{"sandboxID":"sb-allow"}`)); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{template: "tpl"}, c: newTestClient(t, srv)}

		_, err := s.Open(ctx, "", types.SandboxPolicy{Egress: types.EgressPolicy{Allow: []string{"example.com"}}})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if gotReq.Network == nil {
			t.Fatalf("network block missing")
		}
		if !reflect.DeepEqual(gotReq.Network.AllowOut, []string{"example.com"}) {
			t.Fatalf("allowOut %v", gotReq.Network.AllowOut)
		}
		if !reflect.DeepEqual(gotReq.Network.DenyOut, denyPrivateAndMulticastCIDRs) {
			t.Fatalf("denyOut %v", gotReq.Network.DenyOut)
		}
		if gotReq.AllowInternetAccess != nil {
			t.Fatalf("allow_internet_access %+v", gotReq.AllowInternetAccess)
		}
	})

	t.Run("fully refused allowlist denies internet on the wire", func(t *testing.T) {
		var gotReq createRequest
		var raw string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Errorf("read body: %v", err)
			}
			raw = string(body)
			if err := json.Unmarshal(body, &gotReq); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(`{"sandboxID":"sb-filtered"}`)); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{template: "tpl"}, c: newTestClient(t, srv)}

		_, err := s.Open(ctx, "", types.SandboxPolicy{Egress: types.EgressPolicy{
			Allow:         []string{"169.254.169.254/32"},
			PrivateRanges: types.AllowPrivate,
		}})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if gotReq.AllowInternetAccess == nil || *gotReq.AllowInternetAccess {
			t.Fatalf("allow_internet_access %+v", gotReq.AllowInternetAccess)
		}
		if !reflect.DeepEqual(gotReq.Network.DenyOut, linkLocalCIDRs) {
			t.Fatalf("denyOut %v", gotReq.Network.DenyOut)
		}
		if len(gotReq.Network.AllowOut) != 0 {
			t.Fatalf("allowOut %v", gotReq.Network.AllowOut)
		}
		if strings.Contains(raw, `"allowOut"`) {
			t.Fatalf("empty allowOut on the wire: %s", raw)
		}
		if strings.Contains(raw, `"network":{"allow_internet_access"`) {
			t.Fatalf("internet flag duplicated inside network: %s", raw)
		}
	})

	t.Run("empty allow under allow private denies internet on the wire", func(t *testing.T) {
		var gotReq createRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(`{"sandboxID":"sb-empty-allow"}`)); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{template: "tpl"}, c: newTestClient(t, srv)}

		_, err := s.Open(ctx, "", types.SandboxPolicy{Egress: types.EgressPolicy{PrivateRanges: types.AllowPrivate}})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		if gotReq.AllowInternetAccess == nil || *gotReq.AllowInternetAccess {
			t.Fatalf("allow_internet_access %+v, want an explicit false", gotReq.AllowInternetAccess)
		}
		if gotReq.Network != nil {
			t.Fatalf("network block %+v, want none", gotReq.Network)
		}
	})

	t.Run("ref in template position", func(t *testing.T) {
		var gotReq createRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := w.Write([]byte(`{"sandboxID":"sb-restored"}`)); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{template: "tpl"}, c: newTestClient(t, srv)}

		if _, err := s.Open(ctx, "snap-1", types.SandboxPolicy{}); err != nil {
			t.Fatalf("Open: %v", err)
		}
		if gotReq.TemplateID != "snap-1" {
			t.Fatalf("templateID %q", gotReq.TemplateID)
		}
	})

	t.Run("404 names the ref", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{template: "tpl"}, c: newTestClient(t, srv)}

		_, err := s.Open(ctx, "snap-gone", types.SandboxPolicy{})
		if !errors.Is(err, ErrNotFound) {
			t.Fatalf("got %v", err)
		}
		if !strings.Contains(err.Error(), "snap-gone") {
			t.Fatalf("error %q does not name the ref", err.Error())
		}
	})

	t.Run("missing template", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}))
		defer srv.Close()
		s := &Sandbox{cfg: config{}, c: newTestClient(t, srv)}

		if _, err := s.Open(ctx, "", types.SandboxPolicy{}); !errors.Is(err, ErrNoTemplate) {
			t.Fatalf("got %v", err)
		}
	})
}
