package gohan

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
	"pgregory.net/rapid"
)

// The property pins ToolFingerprint's field selection. The drawn object
// serializes in its drawn field order — the order is data the property
// controls, never Go map iteration — and canonicalization must collapse
// order and spelling into one identity. An unselected field must not move
// the identity, a selected one must, and the tool name separates
// identities for identical arguments. Mutations are derived from the drawn
// value instead of drawn, so every failure replays as one minimized input.

type fpKind int

const (
	fpString fpKind = iota
	fpNumber
	fpBool
	fpArray
	fpObject
)

type fpValue struct {
	kind   fpKind
	str    string
	num    int64
	flag   bool
	items  []fpValue
	fields []fpField
}

type fpField struct {
	key   string
	value fpValue
}

// Printable ASCII keeps strconv.Quote output identical to JSON string
// escaping.
var fpRunes = func() []rune {
	runes := make([]rune, 0, 95)
	for c := rune(0x20); c <= 0x7E; c++ {
		runes = append(runes, c)
	}
	return runes
}()

var fpKeyFirst = []rune("abcdefghijklmnopqrstuvwxyz")

var fpKeyRest = []rune("abcdefghijklmnopqrstuvwxyz0123456789_")

func fpKeyGen() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		first := rapid.RuneFrom(fpKeyFirst).Draw(t, "key first")
		rest := rapid.StringOfN(rapid.RuneFrom(fpKeyRest), 0, 11, -1).Draw(t, "key rest")
		return string(first) + rest
	})
}

func fpFieldGen(value *rapid.Generator[fpValue]) *rapid.Generator[fpField] {
	return rapid.Custom(func(t *rapid.T) fpField {
		return fpField{key: fpKeyGen().Draw(t, "field key"), value: value.Draw(t, "field value")}
	})
}

func fpScalarGen() *rapid.Generator[fpValue] {
	return rapid.Custom(func(t *rapid.T) fpValue {
		switch rapid.IntRange(0, 2).Draw(t, "scalar kind") {
		case 0:
			return fpValue{kind: fpString, str: rapid.StringOfN(rapid.RuneFrom(fpRunes), 0, 12, 64).Draw(t, "string")}
		case 1:
			return fpValue{kind: fpNumber, num: rapid.Int64Range(-1000000000, 1000000000).Draw(t, "number")}
		default:
			return fpValue{kind: fpBool, flag: rapid.Bool().Draw(t, "bool")}
		}
	})
}

func fpObjectGen(value *rapid.Generator[fpValue], minLen, maxLen int) *rapid.Generator[[]fpField] {
	return rapid.Custom(func(t *rapid.T) []fpField {
		return rapid.SliceOfNDistinct(fpFieldGen(value), minLen, maxLen, func(f fpField) string {
			return f.key
		}).Draw(t, "fields")
	})
}

var fpNestedValueGen = rapid.Custom(func(t *rapid.T) fpValue {
	switch rapid.IntRange(0, 4).Draw(t, "value kind") {
	case 0, 1, 2:
		return fpScalarGen().Draw(t, "scalar")
	case 3:
		return fpValue{kind: fpArray, items: rapid.SliceOfN(fpScalarGen(), 1, 3).Draw(t, "items")}
	default:
		return fpValue{kind: fpObject, fields: fpObjectGen(fpScalarGen(), 1, 3).Draw(t, "nested fields")}
	}
})

// fpSelectionGen spans the three FingerprintFields modes: an empty list
// pins every field, a full list pins each field explicitly, and a partial
// list rotates a drawn window over the drawn keys, so subset selection
// never depends on map iteration.
func fpSelectionGen(fields []fpField) *rapid.Generator[[]string] {
	return rapid.Custom(func(t *rapid.T) []string {
		switch rapid.IntRange(0, 2).Draw(t, "selection mode") {
		case 0:
			return nil
		case 1:
			keys := make([]string, 0, len(fields))
			for _, f := range fields {
				keys = append(keys, f.key)
			}
			return keys
		default:
			size := rapid.IntRange(1, len(fields)-1).Draw(t, "partial size")
			offset := rapid.IntRange(0, len(fields)-1).Draw(t, "partial offset")
			selected := make([]string, 0, size)
			for i := range size {
				selected = append(selected, fields[(offset+i)%len(fields)].key)
			}
			return selected
		}
	})
}

func fpRender(v fpValue) string {
	switch v.kind {
	case fpString:
		return strconv.Quote(v.str)
	case fpNumber:
		return strconv.FormatInt(v.num, 10)
	case fpBool:
		return strconv.FormatBool(v.flag)
	case fpArray:
		parts := make([]string, len(v.items))
		for i, item := range v.items {
			parts[i] = fpRender(item)
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		parts := make([]string, len(v.fields))
		for i, f := range v.fields {
			parts[i] = strconv.Quote(f.key) + ":" + fpRender(f.value)
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
}

func fpRenderObject(fields []fpField) json.RawMessage {
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, strconv.Quote(f.key)+":"+fpRender(f.value))
	}
	return json.RawMessage("{" + strings.Join(parts, ",") + "}")
}

// mutateFPValue derives a value the original can never equal: strings grow
// by one rune, numbers step by one, booleans flip, arrays gain an item and
// objects change their first member.
func mutateFPValue(v fpValue) fpValue {
	switch v.kind {
	case fpString:
		return fpValue{kind: fpString, str: v.str + "x"}
	case fpNumber:
		return fpValue{kind: fpNumber, num: v.num + 1}
	case fpBool:
		return fpValue{kind: fpBool, flag: !v.flag}
	case fpArray:
		return fpValue{kind: fpArray, items: append(slices.Clone(v.items), fpValue{kind: fpNumber, num: 0})}
	default:
		fields := slices.Clone(v.fields)
		fields[0].value = mutateFPValue(fields[0].value)
		return fpValue{kind: fpObject, fields: fields}
	}
}

func TestToolFingerprintFieldSelectionProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		fields := fpObjectGen(fpNestedValueGen, 2, 6).Draw(t, "object fields")
		name := fpKeyGen().Draw(t, "tool name")
		selected := fpSelectionGen(fields).Draw(t, "selected fields")
		spec := types.ToolSpec{Name: name, FingerprintFields: selected}

		args := fpRenderObject(fields)
		fingerprint := ToolFingerprint(spec, args)

		reversed := slices.Clone(fields)
		slices.Reverse(reversed)
		if permuted := ToolFingerprint(spec, fpRenderObject(reversed)); permuted != fingerprint {
			t.Fatalf("key order changed the fingerprint: %q != %q", fingerprint, permuted)
		}

		idx := rapid.IntRange(0, len(fields)-1).Draw(t, "mutated field")
		pinned := len(selected) == 0 || slices.Contains(selected, fields[idx].key)
		mutated := slices.Clone(fields)
		mutated[idx].value = mutateFPValue(mutated[idx].value)
		mutatedFingerprint := ToolFingerprint(spec, fpRenderObject(mutated))
		if pinned && mutatedFingerprint == fingerprint {
			t.Fatalf("selected field %q did not move the fingerprint %q", fields[idx].key, fingerprint)
		}
		if !pinned && mutatedFingerprint != fingerprint {
			t.Fatalf("unselected field %q moved the fingerprint to %q", fields[idx].key, mutatedFingerprint)
		}

		other := types.ToolSpec{Name: "other-" + name, FingerprintFields: selected}
		if same := ToolFingerprint(other, args); same == fingerprint {
			t.Fatalf("tool name did not separate fingerprints: %q", fingerprint)
		}
	})
}
