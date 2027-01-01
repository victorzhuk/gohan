// Package anthropic implements the gohan model port over the Anthropic
// Messages API. The user wires it in as a types.Model; core never imports
// this package, so no Anthropic type reaches the floor. The provider
// credential travels only in the request header: it never appears in a
// span attribute, a log record or an error string.
package anthropic

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

const providerName = "anthropic"

const defaultMaxTokens = 4096

const anthropicVersion = "2023-06-01"

const defaultEndpoint = "https://api.anthropic.com/v1/messages"

// Config pins one Anthropic endpoint and its credential.
type Config struct {
	Endpoint string
	// APIKey pins one static credential for every tenant.
	//
	// Deprecated: use KeySource; a static key cannot express the per-tenant
	// credential modes the model port mandates.
	APIKey string
	// KeyID names the credential in usage records and telemetry. It must
	// never carry the credential itself.
	KeyID   string
	Profile types.ModelProfile
	// KeySource resolves the credential per call from the principal in ctx.
	KeySource types.ProviderKeySource
	Client    *http.Client
}

// Model is a types.Model over the Anthropic Messages API. One value serves
// every run; per-request state lives only in the call.
type Model struct {
	cfg  Config
	hc   *http.Client
	keys types.ProviderKeySource
}

// New validates the profile and returns the adapter.
func New(cfg Config) (*Model, error) {
	if cfg.Profile.Name == "" {
		return nil, errors.New("anthropic: profile name is required")
	}
	if cfg.Profile.Version == "" {
		return nil, errors.New("anthropic: profile version is required")
	}
	keys, err := credentialSource(cfg)
	if err != nil {
		return nil, err
	}
	return &Model{cfg: cfg, hc: servedClient(cfg), keys: keys}, nil
}

// ProviderKeyID names the configured credential identity admission keys
// by. It never carries the token.
func (m *Model) ProviderKeyID() string { return m.cfg.KeyID }

// credentialSource picks the key source: an explicit KeySource wins, the
// deprecated static APIKey seeds one, and no credential refuses construction
// instead of serving unauthenticated calls.
func credentialSource(cfg Config) (types.ProviderKeySource, error) {
	if cfg.APIKey != "" && cfg.Profile.Keys == types.TenantKey {
		return nil, fmt.Errorf("anthropic: deprecated static APIKey cannot serve TenantKey: %w", types.ErrNoProviderKey)
	}
	if cfg.KeySource != nil {
		return cfg.KeySource, nil
	}
	if cfg.APIKey != "" {
		return staticKey{id: cfg.KeyID, token: cfg.APIKey}, nil
	}
	return nil, fmt.Errorf("anthropic: no credential configured: %w", types.ErrNoProviderKey)
}

// defaultDialer bounds the dial phase of the default client's transport;
// the dialer lives inside DialContext, so the clock stays here where the
// timeout tests can read it.
var defaultDialer = &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}

func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// servedClient returns the client the adapter serves calls on. The
// credential travels in the request header, so a redirect would replay it
// to a target the configuration never chose; the first response is the
// verdict. The default client bounds the connection phases only: dial
// 30 s, TLS handshake 30 s, response header 2 m. The body read follows the
// call context, so a stream lives as long as the caller allows. An
// application-provided default round tripper survives the default client;
// a caller-supplied client keeps its own timeout.
func servedClient(cfg Config) *http.Client {
	if cfg.Client == nil {
		if tr, ok := http.DefaultTransport.(*http.Transport); ok && tr != nil {
			tr = tr.Clone()
			tr.DialContext = defaultDialer.DialContext
			tr.TLSHandshakeTimeout = 30 * time.Second
			tr.ResponseHeaderTimeout = 2 * time.Minute
			return &http.Client{Transport: tr, CheckRedirect: noRedirects}
		}
		return &http.Client{Transport: http.DefaultTransport, CheckRedirect: noRedirects}
	}
	if cfg.Client.CheckRedirect != nil {
		return cfg.Client
	}
	c := *cfg.Client
	c.CheckRedirect = noRedirects
	return &c
}

// staticKey serves the deprecated single-key configuration: it ignores the
// tenant and reports a missing credential when no token is configured.
type staticKey struct {
	id    string
	token string
}

func (s staticKey) ProviderKey(_ context.Context, _, _ string) (types.ProviderCredential, error) {
	if s.token == "" {
		return types.ProviderCredential{}, types.ErrNoProviderKey
	}
	return types.ProviderCredential{ID: s.id, Token: s.token}, nil
}

// resolveKey resolves the credential for one call: under TenantOrPlatformKey
// the tenant credential wins, and only a missing tenant key falls back to
// the platform credential.
func resolveKey(ctx context.Context, keys types.ProviderKeySource, profile types.ModelProfile) (types.ProviderCredential, error) {
	tenant := ""
	principal, hasPrincipal := types.PrincipalFrom(ctx)
	if hasPrincipal {
		tenant = principal.Tenant
	}
	if profile.Keys == types.TenantKey && (!hasPrincipal || tenant == "") {
		return types.ProviderCredential{}, types.ErrNoPrincipal
	}
	switch profile.Keys {
	case types.PlatformKey:
		tenant = ""
	case types.TenantOrPlatformKey:
		if tenant == "" {
			break
		}
		cred, err := keys.ProviderKey(ctx, profile.Name, tenant)
		if err == nil {
			return validated(ctx, keys, profile.Name, cred)
		}
		if !errors.Is(err, types.ErrNoProviderKey) {
			return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
		}
		tenant = ""
	default:
	}
	cred, err := keys.ProviderKey(ctx, profile.Name, tenant)
	if err != nil {
		return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
	}
	return validated(ctx, keys, profile.Name, cred)
}

// validated runs the source's validator when it provides one; an auth
// failure fails the call, it never falls through to another key.
func validated(ctx context.Context, keys types.ProviderKeySource, profile string, cred types.ProviderCredential) (types.ProviderCredential, error) {
	if v, ok := keys.(types.ProviderKeyValidator); ok {
		if err := v.Validate(ctx, profile, cred); err != nil {
			return types.ProviderCredential{}, fmt.Errorf("validate provider key: %w", err)
		}
	}
	return cred, nil
}

// Profile returns the validated profile.
func (m *Model) Profile() types.ModelProfile { return m.cfg.Profile }

// Generate translates the request, calls the endpoint and streams the
// response as model chunks. The caller's own cancellation surfaces as the
// context error; every other failure is a *types.ModelError.
func (m *Model) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		if ctx.Err() != nil {
			yield(types.ModelChunk{}, context.Cause(ctx))
			return
		}
		body, state, err := m.assemble(ctx, req)
		if err != nil {
			yield(types.ModelChunk{}, err)
			return
		}
		resp, keyID, token, err := m.sendCred(ctx, body)
		if err != nil {
			yield(types.ModelChunk{}, err)
			return
		}
		state.token = token
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			mapped := mapErrorWithToken(resp.StatusCode, resp.Header, resp.Body, token)
			// A caller cancel that lands while the error frame is read
			// wins over the classification of a body nobody waits for.
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			yield(types.ModelChunk{}, mapped)
			return
		}
		if drift := servedVersionDrift(resp.Header, m.cfg.Profile); drift != "" {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassVersionDrift,
				Provider: providerName,
				Err:      errors.New(drift),
			})
			return
		}
		m.decode(ctx, resp.Body, req, state, keyID, yield)
	}
}

func (m *Model) sendCred(ctx context.Context, body []byte) (*http.Response, string, string, error) {
	endpoint := m.cfg.Endpoint
	if endpoint == defaultEndpoint && m.cfg.Profile.Endpoint != "" {
		endpoint = m.cfg.Profile.Endpoint
	}
	cred, err := resolveKey(ctx, m.keys, m.cfg.Profile)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", "", context.Cause(ctx)
		}
		return nil, "", "", &types.ModelError{Class: types.ClassAuth, Provider: providerName, Err: err}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(string(body)))
	if err != nil {
		return nil, "", "", &types.ModelError{Class: types.ClassPermanent, Provider: providerName, Err: err}
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", anthropicVersion)
	req.Header.Set("x-api-key", cred.Token)
	resp, err := m.hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", "", context.Cause(ctx)
		}
		return nil, "", "", &types.ModelError{
			Class:    types.ClassTransient,
			Provider: providerName,
			Err:      errors.New(redactToken(cred.Token, fmt.Sprintf("send request: %v", err))),
		}
	}
	return resp, cred.ID, cred.Token, nil
}

func servedVersionDrift(h http.Header, profile types.ModelProfile) string {
	if !profile.Caps.StrictVersion {
		return ""
	}
	served := h.Get("x-served-model")
	if served == "" || served == profile.Version {
		return ""
	}
	return "served model version " + served + " differs from validated version " + profile.Version
}
