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
