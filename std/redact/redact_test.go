package redact

import (
	"context"
	"errors"
	"fmt"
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
