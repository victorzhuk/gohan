package state

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	types "github.com/victorzhuk/gohan/core/types"
	"pgregory.net/rapid"
)

// Generated values stay JSON-stable by construction: floats are finite and
// strings are valid UTF-8, so the in-memory value always equals its decoded
// wire form and the oracle can compare decoded documents.
var safeRunes = func() []rune {
	rs := make([]rune, 0, 104)
	for r := rune(0x20); r <= 0x7E; r++ {
		rs = append(rs, r)
	}
	return append(rs, []rune("éüñ日本語🙂Ωж")...)
}()

func stringGen() *rapid.Generator[string] {
	return rapid.StringOfN(rapid.RuneFrom(safeRunes), 0, 16, 64)
}

// jsonValueGen defers the nested generators to the first draw, which makes
// the recursion lazy.
func jsonValueGen() *rapid.Generator[any] {
	return rapid.Deferred(func() *rapid.Generator[any] {
		return rapid.OneOf[any](
			rapid.Just[any](nil),
			rapid.Bool().AsAny(),
			rapid.Float64Range(-1e6, 1e6).AsAny(),
			stringGen().AsAny(),
			rapid.SliceOfN(rapid.Deferred(jsonValueGen), 0, 3).AsAny(),
			rapid.MapOfN(stringGen(), rapid.Deferred(jsonValueGen), 0, 3).AsAny(),
		)
	})
}

// applyPatch is the oracle's own RFC 6902 reader: it applies ops to doc so
// the property can hold Patch against an independent implementation. It
// extends strict RFC 6902 in one point: a nil node materialises as an empty
// object only while an add walks through or lands below it, which keeps the
// null-to-nonempty-object member adds applicable; replace and remove require
// the existing structure.
func applyPatch(doc any, ops []types.PatchOp) (any, error) {
	for _, op := range ops {
		tokens, err := pointerTokens(op.Path)
		if err != nil {
			return nil, err
		}
		if len(tokens) == 0 {
			if op.Op != "replace" {
				return nil, fmt.Errorf("oracle: %q at the document root", op.Op)
			}
			doc = op.Value
			continue
		}
		parent, err := parentMap(&doc, op.Op, tokens[:len(tokens)-1])
		if err != nil {
			return nil, err
		}
		key := tokens[len(tokens)-1]
		switch op.Op {
		case "add":
			parent[key] = op.Value
		case "replace":
			if _, ok := parent[key]; !ok {
				return nil, fmt.Errorf("oracle: replace of missing %q", op.Path)
			}
			parent[key] = op.Value
		case "remove":
			if _, ok := parent[key]; !ok {
				return nil, fmt.Errorf("oracle: remove of missing %q", op.Path)
			}
			delete(parent, key)
		default:
			return nil, fmt.Errorf("oracle: unknown op %q", op.Op)
		}
	}
	return doc, nil
}

func pointerTokens(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	if !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("oracle: pointer %q misses the leading /", path)
	}
	tokens := strings.Split(path[1:], "/")
	for i, tk := range tokens {
		for j := 0; j < len(tk); j++ {
			if tk[j] != '~' {
				continue
			}
			if j+1 >= len(tk) || (tk[j+1] != '0' && tk[j+1] != '1') {
				return nil, fmt.Errorf("oracle: pointer %q has an invalid ~ escape", path)
			}
			j++
		}
		tk = strings.ReplaceAll(tk, "~1", "/")
		tokens[i] = strings.ReplaceAll(tk, "~0", "~")
	}
	return tokens, nil
}

// parentMap walks tokens from the document root. The nil extension applies
// only when the operation being applied is an add; replace and remove need
// the existing structure.
func parentMap(doc *any, op string, tokens []string) (map[string]any, error) {
	node, ok := (*doc).(map[string]any)
	if !ok {
		if *doc != nil {
			return nil, fmt.Errorf("oracle: parent of %q is not an object", tokens[len(tokens)-1])
		}
		if op != "add" {
			return nil, fmt.Errorf("oracle: %s of %q into a null document", op, tokens[len(tokens)-1])
		}
		node = map[string]any{}
		*doc = node
	}
	for _, tk := range tokens {
		child, ok := node[tk]
		if !ok {
			return nil, fmt.Errorf("oracle: missing parent member %q", tk)
		}
		if child == nil {
			if op != "add" {
				return nil, fmt.Errorf("oracle: parent member %q is null", tk)
			}
			child = map[string]any{}
			node[tk] = child
		}
		m, ok := child.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("oracle: parent member %q is not an object", tk)
		}
		node = m
	}
	return node, nil
}

// Both sides compare exactly with no normalisation: a patch that leaves a
// stale null or an empty object behind fails the property. DeepEqual
// already equates positive and negative zero.
func TestStatePatchApplyProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		prev := jsonValueGen().Draw(t, "prev")
		next := jsonValueGen().Draw(t, "next")
		ops, err := Patch(prev, next)
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		start, err := decode(prev)
		if err != nil {
			t.Fatalf("decode prev: %v", err)
		}
		want, err := decode(next)
		if err != nil {
			t.Fatalf("decode next: %v", err)
		}
		got, err := applyPatch(start, ops)
		if err != nil {
			t.Fatalf("apply: %v", err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("patch did not transform prev into next\nops: %+v\ngot:  %#v\nwant: %#v", ops, got, want)
		}
	})
}
