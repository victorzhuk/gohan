package yamlmini

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

type fataler interface {
	Helper()
	Fatalf(string, ...any)
}

func checkParse(tb fataler, src []byte) {
	tb.Helper()
	entries, err := Parse(src)
	lines := strings.Split(string(src), "\n")
	if err != nil {
		if entries != nil {
			tb.Fatalf("Parse returned entries with an error: %#v", entries)
		}
		if !strings.HasPrefix(err.Error(), "yamlmini: line ") {
			tb.Fatalf("error %q lacks the yamlmini line prefix", err)
		}
		return
	}
	if len(entries) > len(lines) {
		tb.Fatalf("Parse returned %d entries for %d lines: %#v", len(entries), len(lines), entries)
	}
	for _, e := range entries {
		if e.Line < 1 || e.Line > len(lines) {
			tb.Fatalf("entry %q cites line %d outside the %d-line source", e.Key, e.Line, len(lines))
		}
		trimmed := strings.TrimLeft(strings.ReplaceAll(lines[e.Line-1], "\r", ""), " \t")
		m := keyRe.FindStringSubmatch(trimmed)
		if m == nil || m[1] != e.Key {
			tb.Fatalf("entry %q does not head its line %d: %q", e.Key, e.Line, trimmed)
		}
		if e.IsList && e.List == nil {
			tb.Fatalf("entry %q claims a list without items", e.Key)
		}
	}
}

func checkDecode(tb fataler, src []byte) {
	tb.Helper()
	v, err := Decode(src)
	if err != nil {
		if v != nil {
			tb.Fatalf("Decode returned a value with an error: %#v", v)
		}
		if !strings.HasPrefix(err.Error(), "yamlmini: line ") {
			tb.Fatalf("error %q lacks the yamlmini line prefix", err)
		}
		return
	}
	checkValue(tb, v, 1)
}

func checkValue(tb fataler, v any, depth int) {
	tb.Helper()
	if depth > maxDepth {
		tb.Fatalf("decoded value nests deeper than %d levels", maxDepth)
	}
	switch t := v.(type) {
	case nil, string, int64, bool:
	case json.Number:
		if text := string(t); !jsonNumberRe.MatchString(text) || plainIntRe.MatchString(text) {
			tb.Fatalf("decoded json.Number %q is not a non-integer JSON number", text)
		}
	case []any:
		for _, item := range t {
			checkValue(tb, item, depth+1)
		}
	case map[string]any:
		for k, item := range t {
			if !mapKeyRe.MatchString(k) {
				tb.Fatalf("decoded map key %q does not match the mapping grammar", k)
			}
			checkValue(tb, item, depth+1)
		}
	default:
		tb.Fatalf("decoded value of unexpected type %T", v)
	}
}

func TestParseArbitraryInputProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		checkParse(t, rapid.SliceOfN(rapid.Uint8(), 0, 2048).Draw(t, "src"))
	})
}

func TestDecodeArbitraryInputProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		checkDecode(t, rapid.SliceOfN(rapid.Uint8(), 0, 2048).Draw(t, "src"))
	})
}

type entrySpec struct {
	Key   string
	Kind  int
	Value string
	Items []string
}

func plainRunes() []rune {
	runes := make([]rune, 0, 0x7E-0x20+1+6)
	for r := rune(0x20); r <= 0x7E; r++ {
		runes = append(runes, r)
	}
	return append(runes, []rune("éü日本語🙂")...)
}

func keyGen() *rapid.Generator[string] {
	first := rapid.RuneFrom([]rune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz_"))
	rest := rapid.RuneFrom([]rune("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_"))
	return rapid.Custom(func(t *rapid.T) string {
		s := string(first.Draw(t, "first"))
		for i, n := 0, rapid.IntRange(0, 12).Draw(t, "n"); i < n; i++ {
			s += string(rest.Draw(t, "rest"))
		}
		return s
	})
}

// wordGen draws one plain word: a head rune outside the parser marker set,
// then 1 to 24 body runes. Trailing spaces are trimmed because Parse trims
// value and item boundaries, so a word carries interior spaces only.
func wordGen(head, body []rune, label string) *rapid.Generator[string] {
	h := rapid.RuneFrom(head)
	b := rapid.RuneFrom(body)
	return rapid.Custom(func(t *rapid.T) string {
		w := string(h.Draw(t, label+" head"))
		for i, n := 0, rapid.IntRange(1, 24).Draw(t, label+" n"); i < n; i++ {
			w += string(b.Draw(t, label+" rune"))
		}
		return strings.TrimRight(w, " ")
	})
}

func plainTextGen() *rapid.Generator[string] {
	runes := plainRunes()
	head := runesExcept(runes, "&*|>[ ")
	return rapid.Custom(func(t *rapid.T) string {
		words := rapid.SliceOfN(wordGen(head, runes, "plain"), 1, 4).Draw(t, "words")
		return strings.Join(words, " ")
	})
}

func inlineItemGen() *rapid.Generator[string] {
	runes := runesExcept(plainRunes(), ",[]")
	head := runesExcept(runes, "&*|>[ ")
	return rapid.Custom(func(t *rapid.T) string {
		words := rapid.SliceOfN(wordGen(head, runes, "inline"), 1, 4).Draw(t, "words")
		return strings.Join(words, " ")
	})
}

func runesExcept(runes []rune, except string) []rune {
	out := make([]rune, 0, len(runes))
	for _, r := range runes {
		if !strings.ContainsRune(except, r) {
			out = append(out, r)
		}
	}
	return out
}

func entrySpecGen() *rapid.Generator[entrySpec] {
	return rapid.Custom(func(t *rapid.T) entrySpec {
		spec := entrySpec{
			Key:  keyGen().Draw(t, "key"),
			Kind: rapid.IntRange(0, 2).Draw(t, "kind"),
		}
		switch spec.Kind {
		case 0:
			spec.Value = plainTextGen().Draw(t, "value")
		case 1:
			spec.Items = rapid.SliceOfN(inlineItemGen(), 1, 5).Draw(t, "items")
		case 2:
			spec.Items = rapid.SliceOfN(rapid.OneOf(rapid.Just(""), plainTextGen()), 1, 5).Draw(t, "items")
		}
		return spec
	})
}

func renderEntries(specs []entrySpec) []byte {
	var b strings.Builder
	for _, s := range specs {
		switch s.Kind {
		case 0:
			b.WriteString(s.Key + ": " + s.Value + "\n")
		case 1:
			b.WriteString(s.Key + ": [" + strings.Join(s.Items, ", ") + "]\n")
		default:
			b.WriteString(s.Key + ":\n")
			for _, item := range s.Items {
				b.WriteString("  -")
				if item != "" {
					b.WriteString(" " + item)
				}
				b.WriteString("\n")
			}
		}
	}
	return []byte(b.String())
}

func TestParseRenderRoundTripProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		specs := rapid.SliceOfN(entrySpecGen(), 1, 6).Draw(t, "specs")
		src := renderEntries(specs)
		entries, err := Parse(src)
		if err != nil {
			t.Fatalf("Parse rejected rendered entries %q: %v", src, err)
		}
		want := make([]Entry, len(specs))
		no := 1
		for i, s := range specs {
			switch s.Kind {
			case 0:
				want[i] = Entry{Key: s.Key, Value: s.Value, Line: no}
				no++
			case 1:
				want[i] = Entry{Key: s.Key, List: s.Items, IsList: true, Line: no}
				no++
			default:
				want[i] = Entry{Key: s.Key, List: s.Items, IsList: true, Line: no}
				no += 1 + len(s.Items)
			}
		}
		if !reflect.DeepEqual(entries, want) {
			t.Fatalf("round trip mismatch for %q:\n got %#v\nwant %#v", src, entries, want)
		}
	})
}
