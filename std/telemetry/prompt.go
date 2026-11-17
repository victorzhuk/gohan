package telemetry

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// PromptResolver resolves prompt references with a TTL cache, required
// embedded fallbacks and sticky session-hash variant selection. It
// implements types.PromptSource.
type PromptResolver struct {
	mu        sync.Mutex
	cache     map[string]promptCacheEntry
	src       types.PromptSource
	fallbacks map[string]string
	tel       types.Telemetry
	ttl       time.Duration
	variants  map[string][]string
	selector  types.Decider[string, string]
	now       func() time.Time
}

// promptCacheEntry is one cached resolution with its freshness deadline.
type promptCacheEntry struct {
	prompt  types.Prompt
	expires time.Time
}

type promptResolverSettings struct {
	ttl      time.Duration
	variants map[string][]string
	selector types.Decider[string, string]
}

// PromptResolverOption adjusts NewPromptResolver.
type PromptResolverOption func(*promptResolverSettings)

// WithPromptTTL sets the cache lifetime. The default is 5 minutes; a
// non-positive duration is a construction error.
func WithPromptTTL(d time.Duration) PromptResolverOption {
	return func(s *promptResolverSettings) { s.ttl = d }
}

// WithPromptVariants declares the A/B labels one named reference selects
// among when its label is empty. Repeatable per name.
func WithPromptVariants(name string, labels ...string) PromptResolverOption {
	return func(s *promptResolverSettings) { s.variants[name] = append(s.variants[name], labels...) }
}

// WithPromptSelector overrides the sticky selector with a Decider over the
// session hash. A nil decider keeps the default hash selector.
func WithPromptSelector(d types.Decider[string, string]) PromptResolverOption {
	return func(s *promptResolverSettings) { s.selector = d }
}

// NewPromptResolver binds src with the required embedded fallback text per
// prompt name and the emission port for the fallback metric. A nil source,
// an empty fallbacks map, or any empty fallback value is a construction
// error: an unavailable source must never block a run. A nil tel skips
// metric emission.
func NewPromptResolver(src types.PromptSource, fallbacks map[string]string, tel types.Telemetry, opts ...PromptResolverOption) (*PromptResolver, error) {
	if src == nil {
		return nil, errors.New("gohan/telemetry: prompt resolver needs a source")
	}
	if len(fallbacks) == 0 {
		return nil, errors.New("gohan/telemetry: prompt resolver needs embedded fallbacks")
	}
	for name, text := range fallbacks {
		if text == "" {
			return nil, fmt.Errorf("gohan/telemetry: prompt %q: embedded fallback text is empty", name)
		}
	}
	st := promptResolverSettings{ttl: 5 * time.Minute, variants: make(map[string][]string)}
	for _, opt := range opts {
		opt(&st)
	}
	if st.ttl <= 0 {
		return nil, fmt.Errorf("gohan/telemetry: prompt resolver: ttl %s is not positive", st.ttl)
	}
	fb := make(map[string]string, len(fallbacks))
	for name, text := range fallbacks {
		fb[name] = text
	}
	return &PromptResolver{
		cache:     make(map[string]promptCacheEntry),
		src:       src,
		fallbacks: fb,
		tel:       tel,
		ttl:       st.ttl,
		variants:  st.variants,
		selector:  st.selector,
		now:       time.Now,
	}, nil
}

// Prompt resolves one named reference through the bound source. A
// non-empty label is used verbatim; with an empty label and declared
// variants the session hash picks one label stickily, through the default
// modulo selector or the configured decider. A fresh cache entry is
// served without a source call, a source failure serves the stale entry
// when one exists, and with neither a live answer nor a cached one the
// embedded fallback is served and gohan.prompt.fallback is counted once.
// The fallback itself is never cached. A name without an embedded
// fallback fails the resolution, which fails the run start at the core
// call site.
func (r *PromptResolver) Prompt(ctx context.Context, name, label string) (types.Prompt, error) {
	text, ok := r.fallbacks[name]
	if !ok {
		return types.Prompt{}, fmt.Errorf("gohan/telemetry: prompt %q has no embedded fallback", name)
	}
	chosen := label
	if chosen == "" {
		if labels := r.variants[name]; len(labels) > 0 {
			session := ""
			if info, ok := types.RunInfoFrom(ctx); ok {
				session = info.SessionID
			}
			sum := sha256.Sum256([]byte(session))
			hash := hex.EncodeToString(sum[:])
			if r.selector != nil {
				d, err := r.selector.Decide(ctx, hash)
				if err != nil || !slices.Contains(labels, d.Value) {
					return r.fallback(ctx, name, "", text)
				}
				chosen = d.Value
			} else {
				chosen = labels[binary.BigEndian.Uint64(sum[:8])%uint64(len(labels))]
			}
		}
	}
	key := name + "\x00" + chosen
	now := r.now()
	r.mu.Lock()
	entry, cached := r.cache[key]
	r.mu.Unlock()
	if cached && now.Before(entry.expires) {
		return entry.prompt, nil
	}
	p, err := r.src.Prompt(ctx, name, chosen)
	if err != nil {
		if cached {
			return entry.prompt, nil
		}
		return r.fallback(ctx, name, chosen, text)
	}
	if p.Label == "" {
		p.Label = chosen
	}
	r.mu.Lock()
	r.cache[key] = promptCacheEntry{prompt: p, expires: now.Add(r.ttl)}
	r.mu.Unlock()
	return p, nil
}

// fallback serves the embedded text and counts gohan.prompt.fallback
// once.
func (r *PromptResolver) fallback(ctx context.Context, name, label, text string) (types.Prompt, error) {
	if r.tel != nil {
		info, _ := types.RunInfoFrom(ctx)
		attrs := []types.Attr{
			types.String(types.KeyPromptName, name),
			types.String(types.KeyFlow, info.Flow),
		}
		if info.ReleaseID != "" {
			attrs = append(attrs, types.String(types.KeyRelease, info.ReleaseID))
		}
		if info.Variant != "" {
			attrs = append(attrs, types.String(types.KeyVariant, info.Variant))
		}
		r.tel.Count(ctx, MetricPromptFallback, 1, attrs...)
	}
	return types.Prompt{Name: name, Label: label, Version: "fallback", Text: text}, nil
}
