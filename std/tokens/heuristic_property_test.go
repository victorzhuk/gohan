package tokens

import (
	"testing"

	types "github.com/victorzhuk/gohan/core/types"
	"pgregory.net/rapid"
)

func TestHeuristicMonotonicInASCIITextProperty(t *testing.T) {
	ascii := make([]rune, 0, 0x7F-0x20)
	for r := rune(0x20); r <= 0x7E; r++ {
		ascii = append(ascii, r)
	}
	req := func(text string) types.ModelRequest {
		return types.ModelRequest{Messages: []types.Message{
			{Blocks: []types.Block{types.Text{Text: text}}},
		}}
	}
	// The alphabet includes braces and brackets, so appended text can flip
	// jsonLike on a spaces-only prefix; pin one such transition so the
	// classification boundary is always exercised.
	plain := Heuristic.Estimate(req(" "), types.Caps{})
	jsony := Heuristic.Estimate(req(" {"), types.Caps{})
	if jsony < plain {
		t.Fatalf("jsonLike transition lowered the estimate: %d then %d", plain, jsony)
	}
	rapid.Check(t, func(t *rapid.T) {
		s := rapid.StringOfN(rapid.RuneFrom(ascii), 0, 200, -1).Draw(t, "s")
		suffix := rapid.StringOfN(rapid.RuneFrom(ascii), 1, 200, -1).Draw(t, "suffix")
		before := Heuristic.Estimate(req(s), types.Caps{})
		after := Heuristic.Estimate(req(s+suffix), types.Caps{})
		if after < before {
			t.Fatalf("estimate %d for %q dropped to %d after appending %d ASCII bytes %q", before, s, after, len(suffix), suffix)
		}
	})
}
