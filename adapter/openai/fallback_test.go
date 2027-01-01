package openai_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/adapter/openai"
	"github.com/victorzhuk/gohan/core/types"
)

func tenantOrPlatformModel(
	t *testing.T,
	keys *keySource,
	tp *captureTransport,
) *openai.Provider {
	t.Helper()
	p, err := openai.New(openai.Config{
		Profile: types.ModelProfile{
			Name:    fixtureProfile,
			Version: fixtureVersion,
			Keys:    types.TenantOrPlatformKey,
			Caps:    proofCaps(nil),
		},
		Keys:      keys,
		Transport: tp,
	})
	if err != nil {
		t.Fatalf("build provider: %v", err)
	}
	return p
}

func tenantCtx(t *testing.T, tenant string) context.Context {
	return types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: tenant})
}

// drainErrCtx runs one Generate under ctx and returns the first error.
func drainErrCtx(t *testing.T, ctx context.Context, p *openai.Provider) error {
	t.Helper()
	for _, err := range p.Generate(ctx, proofRequest("usage reported")) {
		if err != nil {
			return err
		}
	}
	return nil
}

func TestResolveKeyFallback(t *testing.T) {
	t.Run("tenant key preferred", func(t *testing.T) {
		keys := &keySource{
			id:    fixtureKeyID,
			token: "platform" + "-token",
			byTenant: map[string]types.ProviderCredential{
				"tenant-a": {ID: "key-a", Token: tenantToken("a")},
			},
		}
		tp := &captureTransport{}
		p := tenantOrPlatformModel(t, keys, tp)

		u := lastUsage(t, collectIn(t, tenantCtx(t, "tenant-a"), p, proofRequest("usage reported")))
		if u.KeyID != "key-a" {
			t.Errorf("resolved key id %q, want key-a", u.KeyID)
		}
		if calls := keys.calls; len(calls) != 1 || calls[0].profile != fixtureProfile || calls[0].tenant != "tenant-a" {
			t.Errorf("key source saw %+v, want one %s call for tenant-a", calls, fixtureProfile)
		}
	})

	t.Run("platform fallback on missing tenant key", func(t *testing.T) {
		keys := &keySource{
			id:    fixtureKeyID,
			token: "platform" + "-token",
			errs:  map[string]error{"tenant-a": types.ErrNoProviderKey},
		}
		tp := &captureTransport{}
		p := tenantOrPlatformModel(t, keys, tp)

		u := lastUsage(t, collectIn(t, tenantCtx(t, "tenant-a"), p, proofRequest("usage reported")))
		if u.KeyID != fixtureKeyID {
			t.Errorf("resolved key id %q, want the platform key %q", u.KeyID, fixtureKeyID)
		}
		if len(keys.calls) != 2 {
			t.Fatalf("key source saw %d calls, want 2", len(keys.calls))
		}
		if keys.calls[0].tenant != "tenant-a" || keys.calls[1].tenant != "" {
			t.Errorf("fallback sequence %+v, want tenant-a then the platform call", keys.calls)
		}
		auth := tp.requests[len(tp.requests)-1].Header.Get("Authorization")
		if !strings.Contains(auth, "platform-token") {
			t.Errorf("authorization header %q, want the platform credential", auth)
		}
	})

	t.Run("tenant key fails closed without principal or tenant", func(t *testing.T) {
		keys := &keySource{id: fixtureKeyID, token: "platform" + "-token"}
		tp := &captureTransport{}
		p, err := openai.New(openai.Config{
			Profile: types.ModelProfile{
				Name:    fixtureProfile,
				Version: fixtureVersion,
				Keys:    types.TenantKey,
				Caps:    proofCaps(nil),
			},
			Keys:      keys,
			Transport: tp,
		})
		if err != nil {
			t.Fatalf("build provider: %v", err)
		}
		for _, ctx := range []context.Context{
			context.Background(),
			types.WithPrincipal(context.Background(), types.Principal{Subject: "u1"}),
		} {
			err := drainErrCtx(t, ctx, p)
			if !errors.Is(err, types.ErrNoPrincipal) {
				t.Fatalf("tenant mode error %v, want ErrNoPrincipal", err)
			}
		}
		if len(keys.calls) != 0 {
			t.Errorf("key source saw %+v, want no lookup without a tenant", keys.calls)
		}
		if len(tp.requests) != 0 {
			t.Errorf("transport called %d times, want none", len(tp.requests))
		}
	})

	t.Run("tenant key error propagates", func(t *testing.T) {
		keys := &keySource{
			id:    fixtureKeyID,
			token: "platform" + "-token",
			errs:  map[string]error{"tenant-a": errors.New("tenant key store unreachable")},
		}
		tp := &captureTransport{}
		p := tenantOrPlatformModel(t, keys, tp)

		var got error
		for _, err := range p.Generate(tenantCtx(t, "tenant-a"), proofRequest("usage reported")) {
			if err != nil {
				got = err
				break
			}
		}
		var me *types.ModelError
		if !errors.As(got, &me) || me.Class != types.ClassAuth {
			t.Fatalf("err = %v, want an auth-class model error", got)
		}
		if !strings.Contains(got.Error(), "tenant key store unreachable") {
			t.Errorf("error %v does not carry the tenant key failure", got)
		}
		if len(tp.requests) != 0 {
			t.Errorf("sent %d requests despite the credential failure", len(tp.requests))
		}
		if calls := keys.calls; len(calls) != 1 || calls[0].tenant != "tenant-a" {
			t.Errorf("key source saw %+v, want exactly one tenant-a call and no platform retry", calls)
		}
	})
}
