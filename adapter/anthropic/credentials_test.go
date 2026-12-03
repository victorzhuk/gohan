package anthropic

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

func probeProfile() types.ModelProfile {
	return types.ModelProfile{
		Name:    "claude-test",
		Version: "claude-test-1",
		Caps: types.Caps{
			Tools:            true,
			Constrained:      true,
			Streaming:        true,
			Cache:            types.CacheExplicit,
			CacheBreakpoints: 2,
		},
	}
}

// tenantSentinel assembles the per-tenant sentinel at runtime so no
// credential-shaped literal appears in the test source.
func tenantSentinel(tenant string) string {
	return "sk-ant-tenant-" + tenant + "-token"
}

// recordingKeys records every resolution call and serves one credential, or
// a per-tenant error when one is configured.
type recordingKeys struct {
	cred  types.ProviderCredential
	errs  map[string]error
	calls []keyCall
}

type keyCall struct {
	profile, tenant string
}

func (k *recordingKeys) ProviderKey(_ context.Context, profile, tenant string) (types.ProviderCredential, error) {
	k.calls = append(k.calls, keyCall{profile: profile, tenant: tenant})
	if err, ok := k.errs[tenant]; ok {
		return types.ProviderCredential{}, err
	}
	return k.cred, nil
}

func TestRedirectCarriesNoCredential(t *testing.T) {
	t.Run("default client refuses redirect", func(t *testing.T) {
		var toTarget atomic.Int32
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			toTarget.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()

		var mu sync.Mutex
		var seenKey string
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seenKey = r.Header.Get("x-api-key")
			mu.Unlock()
			w.Header().Set("Location", target.URL+"/steal")
			w.WriteHeader(http.StatusFound)
		}))
		defer origin.Close()

		m, err := New(Config{
			Endpoint: origin.URL,
			APIKey:   sentinelKey,
			KeyID:    "key-1",
			Profile:  probeProfile(),
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if m.hc.Timeout != 0 {
			t.Error("default client sets a whole-call timeout, want none")
		}
		tr, ok := m.hc.Transport.(*http.Transport)
		if !ok {
			t.Fatalf("default client transport = %T, want *http.Transport", m.hc.Transport)
		}
		if tr.DialContext == nil {
			t.Fatal("default transport has no dialer")
		}
		if defaultDialer.Timeout != 30*time.Second {
			t.Errorf("dial timeout %v, want 30s", defaultDialer.Timeout)
		}
		if tr.TLSHandshakeTimeout != 30*time.Second {
			t.Errorf("TLS handshake timeout %v, want 30s", tr.TLSHandshakeTimeout)
		}
		if tr.ResponseHeaderTimeout != 2*time.Minute {
			t.Errorf("response header timeout %v, want 2m", tr.ResponseHeaderTimeout)
		}

		_, err = collectChunks(t.Context(), m, probeReq())
		var me *types.ModelError
		if !errors.As(err, &me) || me.Status != http.StatusFound {
			t.Fatalf("err = %v, want the last response status 302", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if seenKey != sentinelKey {
			t.Errorf("origin request carried x-api-key %q, want the credential", seenKey)
		}
		if n := toTarget.Load(); n != 0 {
			t.Errorf("redirect target received %d requests, want 0", n)
		}
	})

	t.Run("supplied client keeps its policy", func(t *testing.T) {
		tr := &captureTransport{
			status: http.StatusFound,
			header: http.Header{"Location": {"http://127.0.0.1:9/steal"}},
		}
		caller := &http.Client{Transport: tr}
		m := newTestModel(t, tr, func(c *Config) {
			c.Client = caller
		})
		if caller.CheckRedirect != nil {
			t.Error("New mutated the caller's client CheckRedirect")
		}
		if m.hc == caller {
			t.Error("New served calls on the caller's client without the redirect refusal")
		}

		_, err := collectChunks(t.Context(), m, probeReq())
		var me *types.ModelError
		if !errors.As(err, &me) || me.Status != http.StatusFound {
			t.Fatalf("err = %v, want the last response status 302", err)
		}
		if tr.requests != 1 {
			t.Errorf("transport saw %d requests, want 1 with no redirect follow", tr.requests)
		}
	})
}

func TestKeySourceCredential(t *testing.T) {
	t.Run("tenant credential used", func(t *testing.T) {
		tr := &captureTransport{}
		okStream(tr)
		keys := &recordingKeys{cred: types.ProviderCredential{ID: "tenant-key", Token: tenantSentinel("a")}}
		m := newTestModel(t, tr, func(c *Config) {
			c.APIKey = ""
			c.KeyID = ""
			c.KeySource = keys
			c.Profile.Keys = types.TenantOrPlatformKey
		})
		ctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "tenant-a"})

		_, err := collectChunks(ctx, m, probeReq())
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
		if got := tr.headers[len(tr.headers)-1].Get("x-api-key"); got != tenantSentinel("a") {
			t.Errorf("sent x-api-key %q, want the tenant credential", got)
		}
		if calls := keys.calls; len(calls) != 1 || calls[0].profile != "claude-test" || calls[0].tenant != "tenant-a" {
			t.Errorf("key source saw %+v, want one claude-test call for tenant-a", calls)
		}
	})

	t.Run("no credential refused", func(t *testing.T) {
		_, err := New(Config{
			Endpoint: "http://stub/messages",
			Profile:  probeProfile(),
		})
		if !errors.Is(err, types.ErrNoProviderKey) {
			t.Fatalf("err = %v, want ErrNoProviderKey", err)
		}
	})
}

func TestResolveKeyFallback(t *testing.T) {
	t.Run("platform fallback on missing tenant key", func(t *testing.T) {
		tr := &captureTransport{}
		okStream(tr)
		keys := &recordingKeys{
			cred: types.ProviderCredential{ID: "platform-key", Token: sentinelKey},
			errs: map[string]error{"tenant-a": types.ErrNoProviderKey},
		}
		m := newTestModel(t, tr, func(c *Config) {
			c.APIKey = ""
			c.KeyID = ""
			c.KeySource = keys
			c.Profile.Keys = types.TenantOrPlatformKey
		})
		ctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "tenant-a"})

		_, err := collectChunks(ctx, m, probeReq())
		if err != nil {
			t.Fatalf("generate: %v", err)
		}
		if len(keys.calls) != 2 {
			t.Fatalf("key source saw %d calls, want 2", len(keys.calls))
		}
		if keys.calls[0].tenant != "tenant-a" || keys.calls[1].tenant != "" {
			t.Errorf("fallback sequence %+v, want tenant-a then the platform call", keys.calls)
		}
		if got := tr.headers[len(tr.headers)-1].Get("x-api-key"); got != sentinelKey {
			t.Errorf("sent x-api-key %q, want the platform credential", got)
		}
	})

	t.Run("tenant key error propagates", func(t *testing.T) {
		tr := &captureTransport{}
		keys := &recordingKeys{
			cred: types.ProviderCredential{ID: "platform-key", Token: sentinelKey},
			errs: map[string]error{"tenant-a": errors.New("tenant key store unreachable")},
		}
		m := newTestModel(t, tr, func(c *Config) {
			c.APIKey = ""
			c.KeyID = ""
			c.KeySource = keys
			c.Profile.Keys = types.TenantOrPlatformKey
		})
		ctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "tenant-a"})

		_, err := collectChunks(ctx, m, probeReq())
		var me *types.ModelError
		if !errors.As(err, &me) || me.Class != types.ClassAuth {
			t.Fatalf("err = %v, want an auth-class model error", err)
		}
		if !strings.Contains(err.Error(), "tenant key store unreachable") {
			t.Errorf("error %v does not carry the tenant key failure", err)
		}
		if tr.requests != 0 {
			t.Errorf("sent %d requests despite the credential failure", tr.requests)
		}
		if calls := keys.calls; len(calls) != 1 || calls[0].tenant != "tenant-a" {
			t.Errorf("key source saw %+v, want exactly one tenant-a call and no platform retry", calls)
		}
	})
}
