package redact

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
)

var (
	ErrModeUnsupported = errors.New("redaction token mode unsupported")
	ErrTokenCollision  = errors.New("redaction token collision")
	ErrMissingIdentity = errors.New("redaction tenant or session missing")
)

type Counter interface {
	Add(ctx context.Context, name string, value int64)
}

type Option func(*Redactor)

type Redactor struct {
	keys    types.KeySource
	counter Counter
}

func WithCounter(counter Counter) Option { return func(r *Redactor) { r.counter = counter } }

func New(keys types.KeySource, opts ...Option) *Redactor {
	r := &Redactor{keys: keys}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

var _ types.Redactor = (*Redactor)(nil)

type rule struct {
	kind     types.EntityKind
	pattern  *regexp.Regexp
	checksum string
}

var defaultRules = []rule{
	{kind: types.EntityEmail, pattern: regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), checksum: "b10f8c82ac1fdf824efdaf0a60f8c8aaec395bb04a76d5c55f30aa4682d689c4"},
	{kind: types.EntityPhone, pattern: regexp.MustCompile(`\+?[0-9][0-9 ().-]{7,}[0-9]`), checksum: "ba3a2e7556b2cee787bb22deae29a232fb230fa3d6b1fd2793cb04400271fe08"},
	{kind: types.EntityCard, pattern: regexp.MustCompile(`(?:[0-9][ -]?){13,19}`), checksum: "7d6e2f4980087de62ef364816358c116830519f09964e55f6eeaf8d8c3963491"},
	{kind: types.EntityIBAN, pattern: regexp.MustCompile(`[A-Z]{2}[0-9]{2}(?: ?[A-Z0-9]){11,30}`), checksum: "2ab571a87131d4e61ff26964f80a019d7cf66d36a8d7b9303f5c794ca0d91e38"},
	{kind: types.EntityCustom, pattern: regexp.MustCompile(`\b[0-9]{3}-[0-9]{2}-[0-9]{4}\b`), checksum: "7625dd887084213e2f0456f8f26082c52a038be6b5b7c2e12afd5e1e5a459047"},
}

func ValidateRules() error {
	for _, rule := range defaultRules {
		sum := sha256.Sum256([]byte(rule.pattern.String()))
		if hex.EncodeToString(sum[:]) != rule.checksum {
			return fmt.Errorf("redaction rule checksum mismatch for %s: got %x", rule.kind, sum)
		}
	}
	return nil
}

func (r *Redactor) Redact(ctx context.Context, blocks []types.Block, policy types.RedactionPolicy) ([]types.Block, types.RedactionMap, error) {
	if policy.Mode != types.HMACToken {
		return nil, types.RedactionMap{}, ErrModeUnsupported
	}
	info, ok := types.RunInfoFrom(ctx)
	tenant := info.Principal.Tenant
	if !ok || tenant == "" || info.SessionID == "" {
		return nil, types.RedactionMap{}, ErrMissingIdentity
	}
	if r.keys == nil {
		return nil, types.RedactionMap{}, errors.New("redaction key source missing")
	}
	key, err := r.keys.Key(ctx, tenant)
	if err != nil {
		return nil, types.RedactionMap{}, fmt.Errorf("get redaction key: %w", err)
	}
	if len(key) == 0 {
		return nil, types.RedactionMap{}, errors.New("redaction key is empty")
	}
	if err := ValidateRules(); err != nil {
		return nil, types.RedactionMap{}, err
	}
	detectors := policy.Detectors
	if len(detectors) == 0 {
		detectors = []types.Detector{defaultDetector{}}
	}
	var spans []types.Span
	for _, detector := range detectors {
		detected, err := detector.Detect(ctx, blocks)
		if err != nil {
			return nil, types.RedactionMap{}, fmt.Errorf("detect entities: %w", err)
		}
		spans = append(spans, detected...)
	}
	edits, err := mergeSpans(spans, blocks)
	if err != nil {
		return nil, types.RedactionMap{}, err
	}
	entries := make(map[string]types.Entity)
	out := append([]types.Block(nil), blocks...)
	for block, merged := range edits {
		original, ok := blocks[block].(types.Text)
		if !ok {
			return nil, types.RedactionMap{}, errors.New("redaction span is outside text block")
		}
		redacted, err := redactBlock(original, merged, policy, key, info.SessionID, entries)
		if err != nil {
			return nil, types.RedactionMap{}, err
		}
		out[block] = redacted
	}
	return out, types.RedactionMap{Tenant: tenant, Session: info.SessionID, Entries: entries}, nil
}

// blockSpan is one union redaction over a block's original coordinates; the
// contributors are every entity span the union covers.
type blockSpan struct {
	start, end   int
	contributors []types.Span
}

// mergeSpans validates the spans against the original blocks and folds each
// block's overlapping spans into union redactions, so a partially
// overlapping span leaves no plaintext behind and every covered entity
// reaches the map.
func mergeSpans(spans []types.Span, blocks []types.Block) (map[int][]blockSpan, error) {
	sorted := append([]types.Span(nil), spans...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Block != sorted[j].Block {
			return sorted[i].Block < sorted[j].Block
		}
		if sorted[i].Start != sorted[j].Start {
			return sorted[i].Start < sorted[j].Start
		}
		return sorted[i].End < sorted[j].End
	})
	edits := make(map[int][]blockSpan)
	var cur *blockSpan
	for _, span := range sorted {
		if span.Block < 0 || span.Block >= len(blocks) || span.Start < 0 || span.End <= span.Start {
			return nil, errors.New("invalid redaction span")
		}
		original, ok := blocks[span.Block].(types.Text)
		if !ok || span.End > len(original.Text) {
			return nil, errors.New("redaction span is outside text block")
		}
		if cur != nil && cur.start <= span.Start && span.Block == cur.contributors[0].Block && span.Start < cur.end {
			if span.End > cur.end {
				cur.end = span.End
			}
			cur.contributors = append(cur.contributors, span)
			continue
		}
		edits[span.Block] = append(edits[span.Block], blockSpan{
			start:        span.Start,
			end:          span.End,
			contributors: []types.Span{span},
		})
		cur = &edits[span.Block][len(edits[span.Block])-1]
	}
	return edits, nil
}

func redactBlock(original types.Text, merged []blockSpan, policy types.RedactionPolicy, key []byte, session string, entries map[string]types.Entity) (types.Text, error) {
	var b strings.Builder
	pos := 0
	for _, m := range merged {
		b.WriteString(original.Text[pos:m.start])
		token, preserved, err := unionToken(original.Text, m, policy, key, session, entries)
		if err != nil {
			return types.Text{}, err
		}
		if preserved {
			b.WriteString(original.Text[m.start:m.end])
		} else {
			b.WriteString(token)
		}
		pos = m.end
	}
	b.WriteString(original.Text[pos:])
	return types.Text{BlockBase: original.BlockBase, Text: b.String()}, nil
}

// unionToken folds the contributors into one replacement token: the first
// non-preserved entity's token. A union whose every entity is preserved
// stays plaintext and maps nothing. A redacted union maps every
// contributor, so rehydration accounts for each covered value; equal tokens
// with different canonical values still collide.
func unionToken(original string, m blockSpan, policy types.RedactionPolicy, key []byte, session string, entries map[string]types.Entity) (string, bool, error) {
	local := make(map[string]string, len(m.contributors))
	var token string
	for _, span := range m.contributors {
		value := original[span.Start:span.End]
		canonicalValue := canonical(span.Kind, value)
		cur := tokenFor(key, session, span.Kind, canonicalValue)
		if prior, exists := local[cur]; exists && prior != canonicalValue {
			return "", false, ErrTokenCollision
		}
		local[cur] = canonicalValue
		if old, exists := entries[cur]; exists && (old.Kind != span.Kind || canonical(old.Kind, old.Value) != canonicalValue) {
			return "", false, ErrTokenCollision
		}
		if token == "" && !containsKind(policy.Preserve, span.Kind) {
			token = cur
		}
	}
	if token == "" {
		return "", true, nil
	}
	for _, span := range m.contributors {
		value := original[span.Start:span.End]
		canonicalValue := canonical(span.Kind, value)
		cur := tokenFor(key, session, span.Kind, canonicalValue)
		if _, exists := entries[cur]; !exists {
			entries[cur] = types.Entity{Kind: span.Kind, Value: value}
		}
	}
	return token, false, nil
}

func (r *Redactor) Rehydrate(ctx context.Context, blocks []types.Block, m types.RedactionMap) ([]types.Block, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	info, ok := types.RunInfoFrom(ctx)
	tenant := info.Principal.Tenant
	if !ok || tenant == "" || info.SessionID == "" || m.Tenant != tenant || m.Session != info.SessionID {
		return nil, ErrMissingIdentity
	}
	out := append([]types.Block(nil), blocks...)
	for i, block := range out {
		text, ok := block.(types.Text)
		if !ok {
			continue
		}
		for token, entity := range m.Entries {
			text.Text = strings.ReplaceAll(text.Text, token, entity.Value)
		}
		out[i] = text
	}
	return out, nil
}

func tokenFor(key []byte, session string, kind types.EntityKind, value string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%s\x00%s\x00%s", session, kind, value)
	return "<gohan:" + string(kind) + ":" + hex.EncodeToString(mac.Sum(nil)[:12]) + ">"
}

func canonical(kind types.EntityKind, value string) string {
	if kind == types.EntityPhone || kind == types.EntityCard {
		return strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, value)
	}
	return strings.ToLower(strings.TrimSpace(value))
}

func containsKind(kinds []types.EntityKind, kind types.EntityKind) bool {
	for _, candidate := range kinds {
		if candidate == kind {
			return true
		}
	}
	return false
}

type defaultDetector struct{}

func (defaultDetector) Detect(ctx context.Context, blocks []types.Block) ([]types.Span, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var spans []types.Span
	for index, block := range blocks {
		text, ok := block.(types.Text)
		if !ok {
			continue
		}
		for _, rule := range defaultRules {
			for _, loc := range rule.pattern.FindAllStringIndex(text.Text, -1) {
				value := text.Text[loc[0]:loc[1]]
				if !validCandidate(rule.kind, value) {
					continue
				}
				if allDigits(value) && hexRunLength(text.Text, loc[0], loc[1]) >= minIdentityHexRun {
					continue
				}
				spans = append(spans, types.Span{Block: index, Start: loc[0], End: loc[1], Kind: rule.kind})
			}
		}
	}
	return spans, nil
}

func validCandidate(kind types.EntityKind, value string) bool {
	switch kind {
	case types.EntityCard:
		return luhn(value)
	case types.EntityIBAN:
		return iban(value)
	default:
		return true
	}
}

// minIdentityHexRun is the shortest hexadecimal run still treated as an
// identifier: 24 covers a <gohan:kind:hex> token body and the shortest
// digest identity, so a real phone or card glued to a letter stays
// redacted while a content-addressed ref is not.
const minIdentityHexRun = 24

// hexRunLength measures the maximal hexadecimal run containing [start, end).
func hexRunLength(text string, start, end int) int {
	left := start
	for left > 0 && isHexByte(text[left-1]) {
		left--
	}
	right := end
	for right < len(text) && isHexByte(text[right]) {
		right++
	}
	return right - left
}

func allDigits(value string) bool {
	for i := range value {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}

func isHexByte(b byte) bool {
	switch {
	case b >= '0' && b <= '9':
		return true
	case b >= 'a' && b <= 'f':
		return true
	case b >= 'A' && b <= 'F':
		return true
	}
	return false
}

func luhn(value string) bool {
	digits := canonical(types.EntityCard, value)
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		n := int(digits[i] - '0')
		if double {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		double = !double
	}
	return sum%10 == 0
}

func iban(value string) bool {
	compact := strings.ToUpper(strings.ReplaceAll(value, " ", ""))
	if len(compact) < 15 || len(compact) > 34 {
		return false
	}
	rotated := compact[4:] + compact[:4]
	rem := 0
	for _, r := range rotated {
		if r >= '0' && r <= '9' {
			rem = (rem*10 + int(r-'0')) % 97
			continue
		}
		if r < 'A' || r > 'Z' {
			return false
		}
		n := int(r-'A') + 10
		rem = (rem*10 + n/10) % 97
		rem = (rem*10 + n%10) % 97
	}
	return rem == 1
}

func UnknownToken(counter Counter, ctx context.Context) {
	if counter != nil {
		counter.Add(ctx, "gohan.redact.unknown_token", 1)
	}
}
