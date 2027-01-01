// Package openai adapts the gohan model port to an OpenAI-compatible
// chat-completions endpoint.
package openai

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

const defaultEndpoint = "https://api.openai.com/v1"

// Config builds a Provider. The profile carries the capability decisions;
// the endpoint and key source carry the deployment specifics.
type Config struct {
	Profile        types.ModelProfile
	Endpoint       string
	Transport      Transport
	Keys           types.ProviderKeySource
	AffinityHeader string
	// PriorityField names the top-level request field that carries
	// Options.Priority; empty disables priority encoding.
	PriorityField string
	// UnaryOnly selects one tool-free JSON completion per Generate call.
	UnaryOnly bool
	// MaxTokensField selects the wire key that carries Options.MaxTokens:
	// empty means max_tokens, and max_completion_tokens is the only other
	// accepted name.
	MaxTokensField string
	Now            func() time.Time
}

// Transport performs the provider call; *http.Client satisfies it. Do MUST
// NOT follow a redirect: the credential rides the request header. An
// *http.Client with no CheckRedirect is copied with a refusing policy; a
// client with its own policy and every other implementation own that
// refusal.
type Transport interface {
	Do(*http.Request) (*http.Response, error)
}

// Provider is the OpenAI chat-completions adapter.
type Provider struct {
	profile        types.ModelProfile
	endpoint       string
	transport      Transport
	keys           types.ProviderKeySource
	affinityHeader string
	priorityField  string
	unaryOnly      bool
	maxTokensField string
	now            func() time.Time
}

// New validates the profile before the provider serves a single call: a bad
// profile fails construction, never a Generate.
func New(cfg Config) (*Provider, error) {
	p := cfg.Profile
	if cfg.UnaryOnly && (p.Caps.Streaming || p.Caps.Tools || p.Caps.Constrained) {
		return nil, fmt.Errorf("profile %q must disable streaming, tools and constrained output in unary mode", p.Name)
	}
	if !cfg.UnaryOnly && !p.Caps.Streaming {
		return nil, fmt.Errorf("profile %q does not declare streaming", p.Name)
	}
	for _, kind := range modelledKinds {
		if _, ok := p.Caps.Fidelity[kind]; !ok {
			return nil, fmt.Errorf("profile %q declares no fidelity for block kind %q", p.Name, kind)
		}
	}
	if p.Caps.Cache == types.CacheExplicit && p.Caps.CacheBreakpoints <= 0 {
		return nil, fmt.Errorf("profile %q declares explicit cache with no breakpoints", p.Name)
	}
	if cfg.Keys == nil {
		return nil, fmt.Errorf("profile %q has no provider key source", p.Name)
	}
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	transport := refusingTransport(cfg.Transport)
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	maxTokensField := cfg.MaxTokensField
	if maxTokensField == "" {
		maxTokensField = "max_tokens"
	}
	if maxTokensField != "max_tokens" && maxTokensField != "max_completion_tokens" {
		return nil, fmt.Errorf("profile %q: unsupported max tokens field %q", p.Name, cfg.MaxTokensField)
	}
	return &Provider{
		profile:        p,
		endpoint:       endpoint,
		transport:      transport,
		keys:           cfg.Keys,
		affinityHeader: cfg.AffinityHeader,
		priorityField:  cfg.PriorityField,
		unaryOnly:      cfg.UnaryOnly,
		maxTokensField: maxTokensField,
		now:            now,
	}, nil
}

var modelledKinds = []types.BlockKind{
	types.KindText,
	types.KindToolUse,
	types.KindToolResult,
}

// Profile reports the profile the provider was built with.
func (p *Provider) Profile() types.ModelProfile { return p.profile }

type roundTripperTransport struct{ rt http.RoundTripper }

func (t roundTripperTransport) Do(r *http.Request) (*http.Response, error) {
	return t.rt.RoundTrip(r)
}

// noRedirects keeps the first response as the verdict: the credential
// travels in the request header and following a redirect would replay it to
// a target the configuration never chose.
func noRedirects(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// refusingTransport normalizes the caller's transport shape for every
// provider seam: a nil transport becomes the default round tripper, and a
// client without its own redirect policy is copied with the refusing one.
// A client with its own policy and every other implementation stay the
// caller's.
func refusingTransport(transport Transport) Transport {
	if transport == nil {
		return roundTripperTransport{rt: http.DefaultTransport}
	}
	if client, ok := transport.(*http.Client); ok && client.CheckRedirect == nil {
		// The caller's client is copied, never mutated, so its redirect
		// policy stays the caller's.
		c := *client
		c.CheckRedirect = noRedirects
		return &c
	}
	return transport
}

// Generate streams one model call. Every per-call decision — governed Extra
// keys, schema support, the credential — resolves before the transport runs.
func (p *Provider) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		if err := ctx.Err(); err != nil {
			yield(types.ModelChunk{}, context.Cause(ctx))
			return
		}
		if key, ok := governedExtraKey(req.Options.Extra); ok {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Code:     "gohan.extra_governed_key",
				Err:      fmt.Errorf("option extra key %q is governed by the request contract", key),
			})
			return
		}
		if _, ok := req.Options.Extra["metadata"]; ok {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Code:     "gohan.extra_governed_key",
				Err:      fmt.Errorf("option extra key %q is governed by the request contract", "metadata"),
			})
			return
		}
		if len(req.Options.ResponseSchema) > 0 && !p.profile.Caps.Constrained {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Code:     "output_schema_unsupported",
				Err:      fmt.Errorf("profile %q does not declare constrained output", p.profile.Name),
			})
			return
		}
		if p.unaryOnly && usesTools(req) {
			yield(types.ModelChunk{}, &types.ModelError{
				Class: types.ClassPermanent, Provider: p.profile.Name, Code: "unary_tools_unsupported",
			})
			return
		}
		body, err := p.assembleBody(ctx, req)
		if err != nil {
			var modelErr *types.ModelError
			if errors.As(err, &modelErr) {
				yield(types.ModelChunk{}, modelErr)
				return
			}
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Err:      err,
			})
			return
		}
		cred, err := p.resolveKey(ctx)
		if err != nil {
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassAuth,
				Provider: p.profile.Name,
				Err:      err,
			})
			return
		}
		payload, err := marshalBody(body)
		if err != nil {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Err:      fmt.Errorf("encode request: %w", err),
			})
			return
		}
		hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint+"/chat/completions", payload)
		if err != nil {
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Err:      fmt.Errorf("build request: %w", err),
			})
			return
		}
		hreq.Header.Set("Content-Type", "application/json")
		hreq.Header.Set("Authorization", "Bearer "+cred.Token)
		if p.affinityHeader != "" && req.Options.AffinityKey != "" {
			hreq.Header.Set(p.affinityHeader, req.Options.AffinityKey)
		}
		resp, err := p.transport.Do(hreq)
		if err != nil {
			if ctx.Err() != nil {
				yield(types.ModelChunk{}, context.Cause(ctx))
				return
			}
			yield(types.ModelChunk{}, &types.ModelError{
				Class:    types.ClassTransient,
				Provider: p.profile.Name,
				Err:      errors.New("send request: " + redactToken(cred.Token, err.Error())),
			})
			return
		}
		defer func() { _ = resp.Body.Close() }()
		if ctx.Err() != nil {
			yield(types.ModelChunk{}, context.Cause(ctx))
			return
		}
		if resp.StatusCode/100 != 2 {
			yield(types.ModelChunk{}, p.mapResponseError(resp, cred.Token))
			return
		}
		if p.unaryOnly {
			p.unary(ctx, resp.Body, req, cred.ID, cred.Token, yield)
			return
		}
		p.stream(ctx, resp, req, cred.ID, yield)
	}
}

func governedExtraKey(extra map[string]any) (string, bool) {
	for _, key := range slices.Sorted(maps.Keys(extra)) {
		if types.IsGovernedModelOptionKey(key) {
			return key, true
		}
	}
	return "", false
}

// resolveKey resolves the credential for one call: under TenantOrPlatformKey
// the tenant credential wins, and only a missing tenant key falls back to
// the platform credential.
func (p *Provider) resolveKey(ctx context.Context) (types.ProviderCredential, error) {
	tenant := ""
	principal, hasPrincipal := types.PrincipalFrom(ctx)
	if hasPrincipal {
		tenant = principal.Tenant
	}
	switch p.profile.Keys {
	case types.TenantKey:
		if !hasPrincipal || tenant == "" {
			return types.ProviderCredential{}, types.ErrNoPrincipal
		}
	case types.PlatformKey:
		tenant = ""
	case types.TenantOrPlatformKey:
		if tenant == "" {
			break
		}
		cred, err := p.keys.ProviderKey(ctx, p.profile.Name, tenant)
		if err == nil {
			return p.validated(ctx, cred)
		}
		if !errors.Is(err, types.ErrNoProviderKey) {
			return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
		}
		tenant = ""
	default:
	}
	cred, err := p.keys.ProviderKey(ctx, p.profile.Name, tenant)
	if err != nil {
		return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
	}
	return p.validated(ctx, cred)
}

func (p *Provider) validated(ctx context.Context, cred types.ProviderCredential) (types.ProviderCredential, error) {
	if v, ok := p.keys.(types.ProviderKeyValidator); ok {
		if err := v.Validate(ctx, p.profile.Name, cred); err != nil {
			return types.ProviderCredential{}, fmt.Errorf("validate provider key: %w", err)
		}
	}
	return cred, nil
}
