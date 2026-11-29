package std_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	types "github.com/victorzhuk/gohan/core/types"
	std "github.com/victorzhuk/gohan/std"
	"pgregory.net/rapid"
)

var safeRunes = func() []rune {
	rs := make([]rune, 0, 104)
	for r := rune(0x20); r <= 0x7E; r++ {
		rs = append(rs, r)
	}
	return append(rs, []rune("éüñ日本語🙂Ωж")...)
}()

var identifierFirst = []rune("abcdefghijklmnopqrstuvwxyz")

var identifierRest = []rune("abcdefghijklmnopqrstuvwxyz0123456789_")

func identifierGen() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		first := rapid.RuneFrom(identifierFirst).Draw(t, "first")
		rest := rapid.StringOfN(rapid.RuneFrom(identifierRest), 0, 15, -1).Draw(t, "rest")
		return string(first) + rest
	})
}

func descriptionGen() *rapid.Generator[string] {
	return rapid.StringOfN(rapid.RuneFrom(safeRunes), 0, 16, 64)
}

var schemaChars = []rune(`{}"[],:abcdef0123456789 `)

func schemaGen() *rapid.Generator[json.RawMessage] {
	return rapid.Custom(func(t *rapid.T) json.RawMessage {
		if rapid.Bool().Draw(t, "empty") {
			return json.RawMessage("")
		}
		body := rapid.StringOfN(rapid.RuneFrom(schemaChars), 0, 30, 30).Draw(t, "body")
		return json.RawMessage("{" + body + "}")
	})
}

func scopesGen() *rapid.Generator[[]string] {
	return rapid.OneOf(
		rapid.Just[[]string](nil),
		rapid.SliceOfN(identifierGen(), 1, 3),
	)
}

func toolSpecGen() *rapid.Generator[types.ToolSpec] {
	return rapid.Custom(func(t *rapid.T) types.ToolSpec {
		return types.ToolSpec{
			Name:           identifierGen().Draw(t, "name"),
			Description:    descriptionGen().Draw(t, "description"),
			Schema:         schemaGen().Draw(t, "schema"),
			Effect:         types.Effect(rapid.IntRange(0, 2).Draw(t, "effect")),
			RequiredScopes: scopesGen().Draw(t, "scopes"),
			Trust:          types.Trust(rapid.IntRange(0, 1).Draw(t, "trust")),
		}
	})
}

// The pinned file is an unordered set resolved by name and duplicate names
// are last-write-wins, so the generator draws distinct names to keep every
// drawn spec present in the manifest.
func toolSpecsGen(minLen, maxLen int) *rapid.Generator[[]types.ToolSpec] {
	return rapid.SliceOfNDistinct(toolSpecGen(), minLen, maxLen, func(s types.ToolSpec) string {
		return s.Name
	})
}

func TestManifestRoundTripProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		specs := toolSpecsGen(0, 12).Draw(t, "specs")
		data, err := std.MarshalManifest(specs)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		got, err := std.ParseManifest(data)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		want := std.ManifestOf(specs)
		if !maps.Equal(got, want) {
			t.Fatalf("manifest %v, want %v", got, want)
		}
	})
}

func TestManifestOrderIndependentProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		specs := toolSpecsGen(1, 12).Draw(t, "specs")
		forward, err := std.MarshalManifest(specs)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reversed := slices.Clone(specs)
		slices.Reverse(reversed)
		backward, err := std.MarshalManifest(reversed)
		if err != nil {
			t.Fatalf("marshal reversed: %v", err)
		}
		sorted := slices.Clone(specs)
		slices.SortFunc(sorted, func(a, b types.ToolSpec) int { return strings.Compare(a.Name, b.Name) })
		byName, err := std.MarshalManifest(sorted)
		if err != nil {
			t.Fatalf("marshal sorted: %v", err)
		}
		if !bytes.Equal(forward, backward) || !bytes.Equal(forward, byName) {
			t.Fatalf("marshal depends on input order:\n%s\n%s\n%s", forward, backward, byName)
		}
	})
}

func TestManifestDriftProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		specs := toolSpecsGen(1, 12).Draw(t, "specs")
		data, err := std.MarshalManifest(specs)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		pinned, err := std.ParseManifest(data)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if err := std.CheckPinnedManifest(pinned, std.ManifestOf(specs)); err != nil {
			t.Fatalf("unchanged set must pass: %v", err)
		}

		mutated := slices.Clone(specs)
		idx := rapid.IntRange(0, len(mutated)-1).Draw(t, "spec")
		spec := mutated[idx]
		switch rapid.IntRange(0, 3).Draw(t, "mutation") {
		case 0:
			spec.Description += "x"
		case 1:
			spec.Effect = (spec.Effect + 1) % 3
		case 2:
			scopes := slices.Clone(spec.RequiredScopes)
			if len(scopes) == 0 {
				scopes = []string{"scope:drift"}
			} else {
				scopes[0] += "_x"
			}
			spec.RequiredScopes = scopes
		case 3:
			spec.Trust = (spec.Trust + 1) % 2
		}
		mutated[idx] = spec

		var drift types.ErrManifestDrift
		if err := std.CheckPinnedManifest(pinned, std.ManifestOf(mutated)); !errors.As(err, &drift) {
			t.Fatalf("error = %v, want ErrManifestDrift for %q", err, spec.Name)
		}
		if drift.Tool != spec.Name {
			t.Fatalf("Tool = %q, want %q", drift.Tool, spec.Name)
		}
		if err := std.CheckPinnedManifest(pinned, std.ManifestOf(specs)); err != nil {
			t.Fatalf("mutation touched the drawn specs: %v", err)
		}
	})
}
