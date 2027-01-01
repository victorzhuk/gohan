// Package cache owns the harness cache seam: the content-addressed key
// builder and the exact-match store. This package is the only owner of the
// key builder and the store; the cache capability declares no store in
// core, so a host that never enables a cache pays nothing. Redis arrives
// later as a further store behind the same seam: a backend replaces the
// store, never the key builder, and the key contract stays fixed.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// Scope is the principal scope class a CacheStep declares for its entries:
// shared across the tenant's principals, or isolated per user.
type Scope string

const (
	// ScopeShared admits every principal of the tenant to the entry.
	ScopeShared Scope = "shared"
	// ScopeUser pins an entry to the principal that produced it.
	ScopeUser Scope = "per-user"
)

// Manifest is the identity of everything the assembled request depends on
// besides the request itself. Each field is the contributing component's
// identity string (a hash or a version); a component with no identity
// contributes its empty string, which the key renders as an explicit
// absent marker rather than a zero shared with another component.
type Manifest struct {
	Prompts      string
	Chains       string
	Toolset      string
	ModelVersion string
}

// Input is the normalized request a key is built from. The tenant and the
// principal come from the context; the scope class, the manifest, the
// resolved prompt version and the request come from the step.
type Input struct {
	Scope         Scope
	Manifest      Manifest
	PromptVersion string
	Request       types.ModelRequest
}

const absent = "\x00absent"

// ErrMissingIdentity reports a key request that carries no usable
// principal: no principal in ctx, an empty tenant, or, under ScopeUser, an
// empty subject. Refusing keeps principal-less callers from collapsing
// onto one shared key.
var ErrMissingIdentity = errors.New("cache tenant or principal missing")

// ErrInvalidScope reports a key request whose scope class is neither
// shared nor per-user. Refusing keeps an undeclared scope from hashing as
// its own class silently.
var ErrInvalidScope = errors.New("cache scope must be shared or per-user")

// Key builds the contract key: tenant, principal scope class, manifest
// hash (prompts, chains, toolset, model Version), resolved prompt version
// and the normalized request. It refuses requests without an identity (see
// ErrMissingIdentity), so an entry is never keyed across tenants or scope
// classes. The rendering is length-framed per component
// and the result is a SHA-256 hex string, so equal inputs hash equal keys
// in every process. Run attribution (RequestMetadata) is excluded from the
// normalized request: cost tags attribute a run, they are not content.
func Key(ctx context.Context, req Input) (string, error) {
	if req.Scope != ScopeShared && req.Scope != ScopeUser {
		return "", ErrInvalidScope
	}
	p, ok := types.PrincipalFrom(ctx)
	if !ok || p.Tenant == "" {
		return "", ErrMissingIdentity
	}
	if req.Scope == ScopeUser && p.Subject == "" {
		return "", ErrMissingIdentity
	}
	h := sha256.New()
	seg := func(label, val string) {
		if val == "" {
			val = absent
		}
		_, _ = fmt.Fprintf(h, "%s\x1f%d\x1f%s\x1e", label, len(val), val)
	}

	seg("tenant", p.Tenant)
	seg("scope", string(req.Scope))
	if req.Scope == ScopeUser {
		seg("subject", p.Subject)
	}
	seg("manifest.prompts", req.Manifest.Prompts)
	seg("manifest.chains", req.Manifest.Chains)
	seg("manifest.toolset", req.Manifest.Toolset)
	seg("model.version", req.Manifest.ModelVersion)
	seg("prompt.version", req.PromptVersion)

	norm, err := normalize(req.Request)
	if err != nil {
		return "", err
	}
	seg("request", norm)
	return hex.EncodeToString(h.Sum(nil)), nil
}

func normalize(r types.ModelRequest) (string, error) {
	r.Metadata = types.RequestMetadata{}
	if _, marked := r.Options.Extra[chains.ExtraKey]; marked {
		extra := make(map[string]any, len(r.Options.Extra)-1)
		for k, v := range r.Options.Extra {
			if k == chains.ExtraKey {
				continue
			}
			extra[k] = v
		}
		r.Options.Extra = extra
	}
	b, err := jsonv2.Marshal(r, jsonv2.Deterministic(true), json.FormatDurationAsNano(true))
	if err != nil {
		return "", fmt.Errorf("cache: normalize request: %w", err)
	}
	return string(b), nil
}

// The four symbols below are compatibility re-exports of the canonical
// definitions in core/chains. The core package owns them so a host that never
// enables a cache pays nothing; this path keeps the historical names so
// existing importers compile and behave unchanged.

// ExtraKey is the Options.Extra key under which the assembler marks a served
// or written prefix. It is a compatibility re-export of chains.ExtraKey.
const ExtraKey = chains.ExtraKey

// Outcome reports one consult of the store, a hit served or a repopulating
// miss written. It is a compatibility re-export of chains.Outcome.
type Outcome = chains.Outcome

// Mark returns req with the outcome recorded in Options.Extra. It is a
// compatibility re-export of chains.Mark.
func Mark(req types.ModelRequest, o Outcome) types.ModelRequest {
	return chains.Mark(req, o)
}

// OutcomeOf reports the marked outcome of an assembled request. It is a
// compatibility re-export of chains.OutcomeOf.
func OutcomeOf(req types.ModelRequest) (Outcome, bool) {
	return chains.OutcomeOf(req)
}
