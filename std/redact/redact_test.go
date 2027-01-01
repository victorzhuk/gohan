package redact

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestRedactRehydrateAndStoreRoundTrip(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	input := []types.Block{types.Text{Text: "Contact anna@example.com"}}
	redacted, mapping, err := r.Redact(ctx, input, types.RedactionPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	masked := redacted[0].(types.Text).Text
	if masked == input[0].(types.Text).Text || mapping.Tenant != "t1" || mapping.Session != "s1" {
		t.Fatalf("redacted=%q map=%+v", masked, mapping)
	}
	store := stores.NewMemoryRedactionMaps()
	if err := store.Put(ctx, "t1", "s1", mapping); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Get(ctx, "t1", "s1")
	if err != nil {
		t.Fatal(err)
	}
	restored, err := r.Rehydrate(ctx, redacted, loaded)
	if err != nil {
		t.Fatal(err)
	}
	if got := restored[0].(types.Text).Text; got != input[0].(types.Text).Text {
		t.Fatalf("rehydrated = %q", got)
	}
}

func TestRulesAndValidation(t *testing.T) {
	if err := ValidateRules(); err != nil {
		t.Fatal(err)
	}
	if !luhn("4532015112830366") || luhn("4532015112830367") {
		t.Fatal("card checksum validation failed")
	}
	if !iban("GB82 WEST 1234 5698 7654 32") || iban("GB82 WEST 1234 5698 7654 33") {
		t.Fatal("IBAN checksum validation failed")
	}
}

func TestUnsupportedMode(t *testing.T) {
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("key"), nil }))
	_, _, err := r.Redact(context.Background(), nil, types.RedactionPolicy{Mode: types.Vaulted})
	if !errors.Is(err, ErrModeUnsupported) {
		t.Fatalf("error = %v", err)
	}
}

// cardDigits is a synthetic luhn-valid number assembled from fragments, so
// no contiguous literal in this file reads as a real card.
const cardDigits = "4532" + "0151" + "1283" + "0366"

// overlappingIBANText mints an IBAN whose digit body carries the synthetic
// card number, so the default IBAN and card rules detect overlapping spans
// on one block.
func overlappingIBANText(t *testing.T) string {
	t.Helper()
	rest := "00X" + cardDigits + "X00"
	for cc := range 100 {
		candidate := fmt.Sprintf("GB%02d%s", cc, rest)
		if iban(candidate) {
			return candidate
		}
	}
	t.Fatal("no check digits make the overlapping IBAN fixture valid")
	return ""
}

func TestOverlappingSpansRedactFully(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	email := "pay@" + "example" + ".com"
	ibanText := overlappingIBANText(t)
	original := "Contact " + email + " acct " + ibanText + " ok"
	redacted, mapping, err := r.Redact(ctx, []types.Block{types.Text{Text: original}}, types.RedactionPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	text := redacted[0].(types.Text).Text
	for _, leaked := range []string{email, ibanText, cardDigits, ibanText[:4], ibanText[len(ibanText)-2:]} {
		if strings.Contains(text, leaked) {
			t.Fatalf("plaintext survived the merged overlap: %q in %q", leaked, text)
		}
	}
	if got := strings.Count(text, "<gohan:"); got != 2 {
		t.Fatalf("tokens = %d, want one union token for the IBAN region and one for the email", got)
	}
	mapped := map[types.EntityKind]string{}
	for _, entity := range mapping.Entries {
		mapped[entity.Kind] = entity.Value
	}
	for _, kind := range []types.EntityKind{types.EntityEmail, types.EntityIBAN, types.EntityCard, types.EntityPhone} {
		if value, ok := mapped[kind]; !ok || value == "" {
			t.Fatalf("entity kind %v missing from the redaction map: %+v", kind, mapping.Entries)
		}
	}
	if mapped[types.EntityCard] != cardDigits {
		t.Fatalf("card entity = %q", mapped[types.EntityCard])
	}
	restored, err := r.Rehydrate(ctx, redacted, mapping)
	if err != nil {
		t.Fatal(err)
	}
	if got := restored[0].(types.Text).Text; got != original {
		t.Fatalf("rehydrated = %q, want the original text", got)
	}
}

// contentAddressedRef mints a 64-character lowercase hex digest whose
// middle carries a 10-digit run, the shape a content-addressed ref or a
// digest has. The detector must treat the run as a fragment of that
// identifier, not a phone, so the ref survives redaction byte-identical.
const contentAddressedRef = "e3b0c44298fc1c149afb" + "1234567890" + "2427ae41e4649b934ca495991b7852b855"

func TestContentAddressedHexRefSurvivesRedaction(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	redacted, _, err := r.Redact(ctx, []types.Block{types.Text{Text: contentAddressedRef}}, types.RedactionPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	text := redacted[0].(types.Text).Text
	if text != contentAddressedRef {
		t.Fatalf("content-addressed ref was rewritten: %q", text)
	}
	if strings.Contains(text, "<gohan:") {
		t.Fatalf("redaction token inserted into a content-addressed ref: %q", text)
	}
}

// TestShortHexGluedNumberStillDetectedAsPhone pins the other edge of the
// hex boundary: a short hex-glued digit run like ref4155552671 is a phone,
// not an identifier, and must yield a phone span covering the digits.
func TestShortHexGluedNumberStillDetectedAsPhone(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	original := "ref4155552671"
	redacted, mapping, err := r.Redact(ctx, []types.Block{types.Text{Text: original}}, types.RedactionPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	text := redacted[0].(types.Text).Text
	if !strings.Contains(text, "<gohan:phone:") {
		t.Fatalf("phone span missing for %q: redacted to %q", original, text)
	}
	mapped := map[types.EntityKind]string{}
	for _, entity := range mapping.Entries {
		mapped[entity.Kind] = entity.Value
	}
	if got := mapped[types.EntityPhone]; got != "4155552671" {
		t.Fatalf("phone entity = %q, want the digit run 4155552671 (entries %+v)", got, mapping.Entries)
	}
}

func TestTokenCollision(t *testing.T) {
	t.Run("redaction.token-collision-is-error", func(t *testing.T) {
		key := []byte("fixed-key")
		value := "anna@example.com"
		tok := tokenFor(key, "s1", types.EntityEmail, canonical(types.EntityEmail, value))
		entries := map[string]types.Entity{tok: {Kind: types.EntityEmail, Value: "other@example.com"}}
		_, _, err := unionToken(value, blockSpan{
			start:        0,
			end:          len(value),
			contributors: []types.Span{{Block: 0, Start: 0, End: len(value), Kind: types.EntityEmail}},
		}, types.RedactionPolicy{}, key, "s1", entries)
		if !errors.Is(err, ErrTokenCollision) {
			t.Fatalf("err = %v, want ErrTokenCollision", err)
		}
		if entries[tok].Value != "other@example.com" {
			t.Fatalf("existing entry replaced: %+v", entries[tok])
		}
	})
}

func TestTenantKeySource(t *testing.T) {
	input := []types.Block{types.Text{Text: "Contact anna@example.com"}}
	keys := map[string][]byte{
		"tenant-a": []byte("key-a"),
		"tenant-b": []byte("key-b"),
	}
	r := New(KeyFunc(func(_ context.Context, tenant string) ([]byte, error) {
		key, ok := keys[tenant]
		if !ok {
			return nil, fmt.Errorf("redact: no key for tenant %q", tenant)
		}
		return key, nil
	}))
	t.Run("redaction.tokens-use-tenant-key", func(t *testing.T) {
		tokens := map[string]string{}
		for _, tenant := range []string{"tenant-a", "tenant-b"} {
			key := keys[tenant]
			ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: tenant}})
			redacted, mapping, err := r.Redact(ctx, input, types.RedactionPolicy{})
			if err != nil {
				t.Fatalf("err = %v, want nil", err)
			}
			if mapping.Tenant != tenant {
				t.Fatalf("mapping.Tenant = %q, want %q", mapping.Tenant, tenant)
			}
			want := "Contact " + tokenFor(key, "s1", types.EntityEmail, canonical(types.EntityEmail, "anna@example.com"))
			text, ok := redacted[0].(types.Text)
			if !ok {
				t.Fatalf("redacted[0] is %T, want types.Text", redacted[0])
			}
			if text.Text != want {
				t.Fatalf("text = %q, want %q", text.Text, want)
			}
			tokens[tenant] = text.Text
		}
		if tokens["tenant-a"] == tokens["tenant-b"] {
			t.Fatalf("both tenants received the same token: %q", tokens["tenant-a"])
		}
	})
}

type fixedSpansDetector []types.Span

func (d fixedSpansDetector) Detect(context.Context, []types.Block) ([]types.Span, error) {
	return append([]types.Span(nil), d...), nil
}

func TestNestedBlocksRedactAndRehydrate(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	email := "nested@" + "example" + ".com"
	blocks := []types.Block{
		types.Document{
			BlockBase: types.BlockBase{Seq: 1},
			Source:    "upload",
			Meta:      map[string]string{"k": "v"},
			Content: []types.Block{
				types.Text{BlockBase: types.BlockBase{Seq: 2}, Text: "doc " + email},
				types.ToolResult{
					BlockBase: types.BlockBase{Seq: 3},
					ID:        "call-1",
					Content: []types.Block{
						types.Text{BlockBase: types.BlockBase{Seq: 4}, Text: "tool " + email},
					},
				},
			},
		},
		types.Reasoning{BlockBase: types.BlockBase{Seq: 5}, Text: "think " + email, Provider: "p"},
		types.Text{BlockBase: types.BlockBase{Seq: 6}, Text: "top " + email},
	}
	redacted, mapping, err := r.Redact(ctx, blocks, types.RedactionPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	doc, ok := redacted[0].(types.Document)
	if !ok {
		t.Fatalf("redacted[0] is %T, want types.Document", redacted[0])
	}
	if doc.Source != "upload" || doc.Meta["k"] != "v" {
		t.Fatalf("document metadata lost: %+v", doc)
	}
	texts := []string{
		doc.Content[0].(types.Text).Text,
		doc.Content[1].(types.ToolResult).Content[0].(types.Text).Text,
		redacted[1].(types.Reasoning).Text,
		redacted[2].(types.Text).Text,
	}
	for _, text := range texts {
		if strings.Contains(text, email) {
			t.Fatalf("plaintext survived in nested block: %q", text)
		}
		if !strings.Contains(text, "<gohan:email:") {
			t.Fatalf("redaction token missing: %q", text)
		}
	}
	if got := doc.Content[1].(types.ToolResult).ID; got != "call-1" {
		t.Fatalf("tool result id = %q", got)
	}
	if got := redacted[1].(types.Reasoning).Provider; got != "p" {
		t.Fatalf("reasoning provider = %q", got)
	}
	if got := blocks[2].(types.Text).Text; got != "top "+email {
		t.Fatalf("input block mutated: %q", got)
	}
	restored, err := r.Rehydrate(ctx, redacted, mapping)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored, blocks) {
		t.Fatalf("rehydrated = %#v, want %#v", restored, blocks)
	}
}

func TestOverlappingSpansKeepUnionBytes(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	original := "abcdef"
	detector := fixedSpansDetector{
		{Block: 0, Start: 0, End: 3, Kind: types.EntityEmail},
		{Block: 0, Start: 2, End: 5, Kind: types.EntityCustom},
	}
	redacted, mapping, err := r.Redact(ctx, []types.Block{types.Text{Text: original}}, types.RedactionPolicy{Detectors: []types.Detector{detector}})
	if err != nil {
		t.Fatal(err)
	}
	wantUnion := tokenFor([]byte("fixed-key"), "s1", types.EntityEmail, canonical(types.EntityEmail, "abcde"))
	if text := redacted[0].(types.Text).Text; text != wantUnion+"f" {
		t.Fatalf("redacted text = %q, want union token %q plus suffix", text, wantUnion)
	}
	values := map[string]bool{}
	for _, entity := range mapping.Entries {
		values[entity.Value] = true
	}
	for _, want := range []string{"abc", "cde", "abcde"} {
		if !values[want] {
			t.Fatalf("entries missing %q: %+v", want, mapping.Entries)
		}
	}
	restored, err := r.Rehydrate(ctx, redacted, mapping)
	if err != nil {
		t.Fatal(err)
	}
	if got := restored[0].(types.Text).Text; got != original {
		t.Fatalf("rehydrated = %q, want %q", got, original)
	}
}

func TestRehydratePrefixTokensDeterministic(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	mapping := types.RedactionMap{
		Tenant:  "t1",
		Session: "s1",
		Entries: map[string]types.Entity{
			"tok":   {Kind: types.EntityEmail, Value: "short"},
			"token": {Kind: types.EntityEmail, Value: "tok"},
		},
	}
	input := []types.Block{types.Text{Text: "token tok"}}
	for range 32 {
		restored, err := r.Rehydrate(ctx, input, mapping)
		if err != nil {
			t.Fatal(err)
		}
		if got := restored[0].(types.Text).Text; got != "tok short" {
			t.Fatalf("rehydrated = %q, want single-pass longest-first %q", got, "tok short")
		}
	}
}

func TestEmptyDetectorsUseDefaultRules(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	email := "default@" + "example" + ".com"
	wantToken := tokenFor([]byte("fixed-key"), "s1", types.EntityEmail, canonical(types.EntityEmail, email))
	for _, detectors := range [][]types.Detector{nil, {}} {
		redacted, mapping, err := r.Redact(ctx, []types.Block{types.Text{Text: "Contact " + email}}, types.RedactionPolicy{Mode: types.HMACToken, Detectors: detectors})
		if err != nil {
			t.Fatal(err)
		}
		text := redacted[0].(types.Text).Text
		if strings.Contains(text, email) || !strings.Contains(text, "<gohan:email:") {
			t.Fatalf("empty detectors skipped default redaction: %q", text)
		}
		if _, ok := mapping.Entries[wantToken]; !ok {
			t.Fatalf("entries = %+v, want default email token %q", mapping.Entries, wantToken)
		}
	}
}

type metadataSpanDetector struct{}

func (metadataSpanDetector) Detect(_ context.Context, blocks []types.Block) ([]types.Span, error) {
	if len(blocks) != 2 {
		return nil, fmt.Errorf("blocks = %d, want 2 original blocks", len(blocks))
	}
	doc, ok := blocks[0].(types.Document)
	if !ok || doc.Meta["tag"] != "upload" {
		return nil, fmt.Errorf("container metadata = %#v", blocks[0])
	}
	return []types.Span{{Block: 1, Start: 0, End: len("secret"), Kind: types.EntityCustom}}, nil
}

type nestedCustomDetector struct{ target string }

func (d nestedCustomDetector) Detect(_ context.Context, blocks []types.Block) ([]types.Span, error) {
	var spans []types.Span
	find := func(i int, text string) {
		if idx := strings.Index(text, d.target); idx >= 0 {
			spans = append(spans, types.Span{Block: i, Start: idx, End: idx + len(d.target), Kind: types.EntityCustom})
		}
	}
	for i, block := range blocks {
		switch block := block.(type) {
		case types.Text:
			find(i, block.Text)
		case types.Reasoning:
			find(i, block.Text)
		case types.Document:
			if len(block.Content) == 1 {
				if text, ok := block.Content[0].(types.Text); ok {
					find(i, text.Text)
				}
			}
		case types.ToolResult:
			if len(block.Content) == 1 {
				if text, ok := block.Content[0].(types.Text); ok {
					find(i, text.Text)
				}
			}
		}
	}
	return spans, nil
}

func TestNestedCustomDetectorSpans(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	const target = "secret-key"
	blocks := []types.Block{
		types.Document{
			BlockBase: types.BlockBase{Seq: 1},
			Source:    "upload",
			Content: []types.Block{
				types.Text{BlockBase: types.BlockBase{Seq: 2}, Text: "doc "},
				types.ToolResult{
					BlockBase: types.BlockBase{Seq: 3},
					ID:        "call-1",
					Content: []types.Block{
						types.Text{BlockBase: types.BlockBase{Seq: 4}, Text: "tool " + target + " end"},
					},
				},
			},
		},
		types.Text{BlockBase: types.BlockBase{Seq: 5}, Text: "top " + target + " end"},
	}
	redacted, mapping, err := r.Redact(ctx, blocks, types.RedactionPolicy{Mode: types.HMACToken, Detectors: []types.Detector{nestedCustomDetector{target: target}}})
	if err != nil {
		t.Fatal(err)
	}
	wantToken := tokenFor([]byte("fixed-key"), "s1", types.EntityCustom, canonical(types.EntityCustom, target))
	doc := redacted[0].(types.Document)
	if got := doc.Content[1].(types.ToolResult).Content[0].(types.Text).Text; got != "tool "+wantToken+" end" {
		t.Fatalf("nested tool text = %q, want token %q", got, wantToken)
	}
	if got := redacted[1].(types.Text).Text; got != "top "+wantToken+" end" {
		t.Fatalf("top-level text = %q, want token %q", got, wantToken)
	}
	if entity, ok := mapping.Entries[wantToken]; !ok || entity.Value != target {
		t.Fatalf("entries = %+v, want custom entity %q", mapping.Entries, target)
	}
	restored, err := r.Rehydrate(ctx, redacted, mapping)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored, blocks) {
		t.Fatalf("rehydrated = %#v, want %#v", restored, blocks)
	}
}

func TestCustomDetectorUsesOriginalBlockCoordinates(t *testing.T) {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1"}})
	r := New(KeyFunc(func(context.Context, string) ([]byte, error) { return []byte("fixed-key"), nil }))
	blocks := []types.Block{
		types.Document{
			BlockBase: types.BlockBase{Seq: 1},
			Meta:      map[string]string{"tag": "upload"},
			Content: []types.Block{
				types.Text{BlockBase: types.BlockBase{Seq: 2}, Text: "first nested"},
				types.Text{BlockBase: types.BlockBase{Seq: 3}, Text: "second nested"},
			},
		},
		types.Text{BlockBase: types.BlockBase{Seq: 4}, Text: "secret tail"},
	}
	redacted, mapping, err := r.Redact(ctx, blocks, types.RedactionPolicy{Mode: types.HMACToken, Detectors: []types.Detector{metadataSpanDetector{}}})
	if err != nil {
		t.Fatal(err)
	}
	doc, ok := redacted[0].(types.Document)
	if !ok {
		t.Fatalf("redacted[0] is %T, want types.Document", redacted[0])
	}
	if got := doc.Content[0].(types.Text).Text; got != "first nested" {
		t.Fatalf("nested text rewritten as %q", got)
	}
	if got := doc.Content[1].(types.Text).Text; got != "second nested" {
		t.Fatalf("nested text rewritten as %q", got)
	}
	wantToken := tokenFor([]byte("fixed-key"), "s1", types.EntityCustom, canonical(types.EntityCustom, "secret"))
	if got := redacted[1].(types.Text).Text; got != wantToken+" tail" {
		t.Fatalf("redacted text = %q, want %q", got, wantToken+" tail")
	}
	entity, ok := mapping.Entries[wantToken]
	if !ok || entity.Kind != types.EntityCustom || entity.Value != "secret" {
		t.Fatalf("entries = %+v, want custom entity %q", mapping.Entries, wantToken)
	}
	restored, err := r.Rehydrate(ctx, redacted, mapping)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(restored, blocks) {
		t.Fatalf("rehydrated = %#v, want %#v", restored, blocks)
	}
}
