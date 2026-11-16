package e2b

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientConfig(t *testing.T) {
	t.Run("env resolution", func(t *testing.T) {
		t.Setenv("E2B_API_KEY", "env-key")
		t.Setenv("E2B_API_URL", "http://env-url")
		cfg, err := newConfig()
		if err != nil {
			t.Fatalf("newConfig: %v", err)
		}
		if cfg.apiKey != "env-key" || cfg.apiURL != "http://env-url" {
			t.Fatalf("got %q %q", cfg.apiKey, cfg.apiURL)
		}
	})

	t.Run("option beats env", func(t *testing.T) {
		t.Setenv("E2B_API_KEY", "env-key")
		t.Setenv("E2B_API_URL", "http://env-url")
		cfg, err := newConfig(WithAPIKey("opt-key"), WithAPIURL("http://opt-url"))
		if err != nil {
			t.Fatalf("newConfig: %v", err)
		}
		if cfg.apiKey != "opt-key" || cfg.apiURL != "http://opt-url" {
			t.Fatalf("got %q %q", cfg.apiKey, cfg.apiURL)
		}
	})

	t.Run("default url", func(t *testing.T) {
		t.Setenv("E2B_API_URL", "")
		cfg, err := newConfig(WithAPIKey("k"))
		if err != nil {
			t.Fatalf("newConfig: %v", err)
		}
		if cfg.apiURL != defaultAPIURL {
			t.Fatalf("got %q", cfg.apiURL)
		}
	})

	t.Run("missing credential", func(t *testing.T) {
		t.Setenv("E2B_API_KEY", "")
		if _, err := newConfig(); !errors.Is(err, ErrNoCredential) {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("sandbox url then domain", func(t *testing.T) {
		t.Setenv("E2B_SANDBOX_URL", "https://sandbox")
		t.Setenv("E2B_DOMAIN", "https://domain")
		cfg, err := newConfig(WithAPIKey("k"))
		if err != nil {
			t.Fatalf("newConfig: %v", err)
		}
		if cfg.sandboxDomain != "https://sandbox" {
			t.Fatalf("got %q", cfg.sandboxDomain)
		}

		t.Setenv("E2B_SANDBOX_URL", "")
		cfg, err = newConfig(WithAPIKey("k"))
		if err != nil {
			t.Fatalf("newConfig: %v", err)
		}
		if cfg.sandboxDomain != "https://domain" {
			t.Fatalf("got %q", cfg.sandboxDomain)
		}
	})

	t.Run("template only from option", func(t *testing.T) {
		t.Setenv("E2B_API_KEY", "")
		cfg, err := newConfig(WithAPIKey("k"), WithTemplate("tpl"))
		if err != nil {
			t.Fatalf("newConfig: %v", err)
		}
		if cfg.template != "tpl" {
			t.Fatalf("got %q", cfg.template)
		}
	})
}

func TestControlPlaneClient(t *testing.T) {
	ctx := context.Background()
	apiKey := "test-key"

	t.Run("create", func(t *testing.T) {
		var gotReq createRequest
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v2/sandboxes" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("X-API-Key") != apiKey {
				t.Errorf("got auth %q", r.Header.Get("X-API-Key"))
			}
			if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
				t.Errorf("decode body: %v", err)
			}
			w.Header().Set("Content-Type", "application/json")
			if _, err := fmt.Fprint(w, `{"sandboxID":"sb-new"}`); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		defer srv.Close()
		c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
		info, err := c.create(ctx, createRequest{TemplateID: "tpl", Metadata: map[string]string{"k": "v"}})
		if err != nil {
			t.Fatalf("create: %v", err)
		}
		if info.SandboxID != "sb-new" {
			t.Fatalf("got %q", info.SandboxID)
		}
		if gotReq.TemplateID != "tpl" || gotReq.Metadata["k"] != "v" {
			t.Fatalf("got %+v", gotReq)
		}
	})

	t.Run("connect", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/v2/sandboxes/sb-1/connect" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("X-API-Key") != apiKey {
				t.Errorf("got auth %q", r.Header.Get("X-API-Key"))
			}
			if _, err := fmt.Fprint(w, `{"sandboxID":"sb-1"}`); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		defer srv.Close()
		c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
		info, err := c.connect(ctx, "sb-1")
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		if info.SandboxID != "sb-1" {
			t.Fatalf("got %q", info.SandboxID)
		}
	})

	t.Run("pause", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/sandboxes/sb-1/pause" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("X-API-Key") != apiKey {
				t.Errorf("got auth %q", r.Header.Get("X-API-Key"))
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
		if err := c.pause(ctx, "sb-1"); err != nil {
			t.Fatalf("pause: %v", err)
		}
	})

	t.Run("kill", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodDelete || r.URL.Path != "/sandboxes/sb-1" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("X-API-Key") != apiKey {
				t.Errorf("got auth %q", r.Header.Get("X-API-Key"))
			}
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
		if err := c.kill(ctx, "sb-1"); err != nil {
			t.Fatalf("kill: %v", err)
		}
	})

	t.Run("list", func(t *testing.T) {
		var gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/sandboxes" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("X-API-Key") != apiKey {
				t.Errorf("got auth %q", r.Header.Get("X-API-Key"))
			}
			gotQuery = r.URL.RawQuery
			if _, err := fmt.Fprint(w, `{"sandboxes":[{"sandboxID":"sb-1","state":"running","metadata":{"gohan.adapter":"e2b"}}],"nextToken":"n1"}`); err != nil {
				t.Errorf("write response: %v", err)
			}
		}))
		defer srv.Close()
		c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
		page, err := c.list(ctx, "running", "")
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(page.Sandboxes) != 1 || page.Sandboxes[0].SandboxID != "sb-1" || page.NextToken != "n1" {
			t.Fatalf("got %+v", page)
		}
		if gotQuery != "limit=100&state=running" {
			t.Fatalf("got query %q", gotQuery)
		}

		if _, err := c.list(ctx, "running", "n1"); err != nil {
			t.Fatalf("list: %v", err)
		}
		if gotQuery != "limit=100&nextToken=n1&state=running" {
			t.Fatalf("got query %q", gotQuery)
		}
	})

	t.Run("set network", func(t *testing.T) {
		var body []byte
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPut || r.URL.Path != "/sandboxes/sb-1/network" {
				t.Errorf("got %s %s", r.Method, r.URL.Path)
			}
			if r.Header.Get("X-API-Key") != apiKey {
				t.Errorf("got auth %q", r.Header.Get("X-API-Key"))
			}
			body, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusNoContent)
		}))
		defer srv.Close()
		c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
		if err := c.setNetwork(ctx, "sb-1", networkConfig{AllowInternetAccess: new(false), DenyOut: []string{"10.0.0.0/8"}}); err != nil {
			t.Fatalf("setNetwork: %v", err)
		}
		var got map[string]any
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if got["allow_internet_access"] != false {
			t.Fatalf("got %v", got)
		}
	})

	for _, tc := range []struct {
		name   string
		status int
		want   error
	}{
		{"401", http.StatusUnauthorized, ErrUnauthorized},
		{"404", http.StatusNotFound, ErrNotFound},
		{"409", http.StatusConflict, ErrConflict},
	} {
		t.Run("status "+tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
			_, err := c.create(ctx, createRequest{TemplateID: "tpl"})
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v", err)
			}
		})
	}

	t.Run("unexpected status", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer srv.Close()
		c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
		_, err := c.create(ctx, createRequest{TemplateID: "tpl"})
		if err == nil || errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("transport failure stays untyped", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		srv.Close()
		c := &client{baseURL: srv.URL, apiKey: apiKey, http: srv.Client()}
		_, err := c.create(ctx, createRequest{TemplateID: "tpl"})
		if err == nil || errors.Is(err, ErrUnauthorized) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
			t.Fatalf("got %v", err)
		}
	})
}
