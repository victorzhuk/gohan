package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// ProviderCompact folds history through the /responses/compact primitive.
// It implements the stores.Compactor contract adapter-side over the same
// endpoint and credential seam the Provider uses; core never imports this
// package, so the caller binds it through ContextPolicy.Compactor.
type ProviderCompact struct {
	profile   types.ModelProfile
	endpoint  string
	transport Transport
	keys      types.ProviderKeySource
}

// NewProviderCompact pins the compactor to the provider configuration. The
// credential travels in the request header, so the transport refuses
// redirects; an endpoint that cannot serve the Responses compact primitive
// fails construction.
func NewProviderCompact(cfg Config) (*ProviderCompact, error) {
	if cfg.Profile.Name == "" {
		return nil, fmt.Errorf("profile %q: compaction needs a profile name", cfg.Profile.Name)
	}
	if cfg.Keys == nil {
		return nil, fmt.Errorf("profile %q has no provider key source", cfg.Profile.Name)
	}
	base := cfg.Endpoint
	if base == "" {
		base = defaultEndpoint
	}
	endpoint, err := compactEndpoint(base)
	if err != nil {
		return nil, fmt.Errorf("profile %q: %w", cfg.Profile.Name, err)
	}
	return &ProviderCompact{
		profile:   cfg.Profile,
		endpoint:  endpoint,
		transport: refusingTransport(cfg.Transport),
		keys:      cfg.Keys,
	}, nil
}

// compactEndpoint derives the Responses compact primitive URL. An endpoint
// already addressed to the Responses API is normalized; a Chat Completions
// or other non-Responses primitive is refused before transport runs.
func compactEndpoint(endpoint string) (string, error) {
	trimmed := strings.TrimRight(endpoint, "/")
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("endpoint %q is not an absolute URL", endpoint)
	}
	switch {
	case strings.HasSuffix(trimmed, "/responses/compact"):
		return trimmed, nil
	case strings.HasSuffix(trimmed, "/responses"):
		return trimmed + "/compact", nil
	case strings.HasSuffix(trimmed, "/chat/completions"),
		strings.HasSuffix(trimmed, "/completions"),
		strings.HasSuffix(trimmed, "/embeddings"),
		strings.HasSuffix(trimmed, "/audio/transcriptions"),
		strings.HasSuffix(trimmed, "/audio/speech"),
		strings.HasSuffix(trimmed, "/images/generations"),
		strings.HasSuffix(trimmed, "/moderations"):
		return "", fmt.Errorf("endpoint %q does not serve the Responses compact primitive", endpoint)
	default:
		return trimmed + "/responses/compact", nil
	}
}

// ServedModes declares the Caps.Compaction modes the compactor serves:
// /responses/compact returns an opaque encrypted item, so it serves opaque
// mode.
func (c *ProviderCompact) ServedModes() []types.CompactionMode {
	return []types.CompactionMode{types.CompactionOpaqueCap}
}

// Compact folds the covered prefix the caller selected into one
// types.Compaction. The returned item travels as the provider sent it: the
// block holds the response bytes verbatim and the request encoder renders
// them byte-identically, never pruned or rewritten. The block records the
// endpoint identity in Model and covers exactly History.Version.
func (c *ProviderCompact) Compact(ctx context.Context, h stores.History, p types.ModelProfile) (types.Compaction, error) {
	if !servesModes(c.ServedModes(), p.Caps.Compaction) {
		return types.Compaction{}, fmt.Errorf("openai: profile %q: compaction mode %d: /responses/compact serves opaque compaction only", p.Name, p.Caps.Compaction)
	}
	item, err := c.compact(ctx, h, p)
	if err != nil {
		return types.Compaction{}, err
	}
	return types.Compaction{
		Kind:       types.CompactionOpaque,
		CoversUpTo: h.Version,
		Opaque:     types.Raw{Provider: p.Name, Value: item},
		Model:      p.Name,
	}, nil
}

func (c *ProviderCompact) compact(ctx context.Context, h stores.History, p types.ModelProfile) (json.RawMessage, error) {
	cred, err := c.resolveKey(ctx, p)
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, err
	}
	body, err := json.Marshal(map[string]any{
		"model": p.Version,
		"input": compactTranscript(h.Messages),
	})
	if err != nil {
		return nil, fmt.Errorf("encode compact request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("build compact request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cred.Token)
	resp, err := c.transport.Do(req)
	if err != nil {
		if ctxErr := context.Cause(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("send compact request: %s", redactToken(cred.Token, err.Error()))
	}
	defer func() { _ = resp.Body.Close() }()
	if ctxErr := context.Cause(ctx); ctxErr != nil {
		return nil, ctxErr
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("profile %q: compact primitive status %d", p.Name, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		if ctxErr := context.Cause(ctx); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("read compact item: %s", redactToken(cred.Token, err.Error()))
	}
	var reply struct {
		Output json.RawMessage `json:"output"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, fmt.Errorf("profile %q: decode compact response: %s", p.Name, redactToken(cred.Token, err.Error()))
	}
	output := bytes.TrimSpace(reply.Output)
	if len(output) == 0 || output[0] != '[' || !json.Valid(output) {
		return nil, fmt.Errorf("profile %q: compact primitive returned no output items", p.Name)
	}
	return json.RawMessage(output), nil
}

func (c *ProviderCompact) resolveKey(ctx context.Context, p types.ModelProfile) (types.ProviderCredential, error) {
	tenant := ""
	principal, hasPrincipal := types.PrincipalFrom(ctx)
	if hasPrincipal {
		tenant = principal.Tenant
	}
	if p.Keys == types.TenantKey && (!hasPrincipal || tenant == "") {
		return types.ProviderCredential{}, types.ErrNoPrincipal
	}
	switch p.Keys {
	case types.PlatformKey:
		tenant = ""
	case types.TenantOrPlatformKey:
		if tenant == "" {
			break
		}
		cred, err := c.keys.ProviderKey(ctx, p.Name, tenant)
		if err == nil {
			return c.validated(ctx, p.Name, cred)
		}
		if !errors.Is(err, types.ErrNoProviderKey) {
			return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
		}
		tenant = ""
	default:
	}
	cred, err := c.keys.ProviderKey(ctx, p.Name, tenant)
	if err != nil {
		return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
	}
	return c.validated(ctx, p.Name, cred)
}

func (c *ProviderCompact) validated(ctx context.Context, profile string, cred types.ProviderCredential) (types.ProviderCredential, error) {
	if v, ok := c.keys.(types.ProviderKeyValidator); ok {
		if err := v.Validate(ctx, profile, cred); err != nil {
			return types.ProviderCredential{}, fmt.Errorf("validate provider key: %w", err)
		}
	}
	return cred, nil
}

// compactTranscript renders the covered history as Responses API input
// items: plain role/content turns.
func compactTranscript(msgs []types.Message) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, map[string]any{"role": string(m.Role), "content": blocksPlainText(m.Blocks)})
	}
	return out
}

func blocksPlainText(blocks []types.Block) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if t, ok := b.(types.Text); ok {
			parts = append(parts, t.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func servesModes(modes []types.CompactionMode, mode types.CompactionMode) bool {
	for _, m := range modes {
		if m == mode {
			return true
		}
	}
	return false
}
