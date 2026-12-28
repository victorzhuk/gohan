package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// compileTree type-checks a fixture tree as a standalone module before any
// compatibility assertion runs. A compatibility miss must never be
// confounded with a fixture that fails to build: this gate turns a broken
// fixture into a fixture error, not into a misleading break report.
func compileTree(t *testing.T, dir string) {
	t.Helper()
	cmd := exec.Command("go", "build", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("fixture tree does not compile: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
}

func mentionsBreak(breaks []breakage, substr string) bool {
	for _, b := range breaks {
		if strings.Contains(string(b), substr) {
			return true
		}
	}
	return false
}

// TestSemanticCompatibility pins the required semantic behavior of the
// compatibility checker over legal Go source pairs: identity and inferred
// types matter, textual qualified-name matches alone must not, and keyed
// struct growth is compatible.
func TestSemanticCompatibility(t *testing.T) {
	const mod = "module example.com/m\n\ngo 1.27\n"

	t.Run("generic method removal is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\ntype Box[T any] struct {\n\tvalue T\n}\n\nfunc (b *Box[T]) Get() T { return b.value }\n\nfunc (b *Box[T]) Put(v T) { b.value = v }\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\ntype Box[T any] struct {\n\tvalue T\n}\n\nfunc (b *Box[T]) Put(v T) { b.value = v }\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			t.Fatalf("removal of generic method (Box[T]) Get reported as compatible; want a break naming method Get on the generic receiver")
		}
		if !mentionsBreak(got, "Get") {
			t.Fatalf("break for removal of method Get on generic receiver Box[T] not reported; got %v", got)
		}
	})

	t.Run("inferred variable type change is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nfunc floor() int { return 1 }\n\nvar Threshold = floor()\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nfunc floor() int64 { return 1 }\n\nvar Threshold = floor()\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			t.Fatalf("exported var Threshold inferring int changed to inferring int64 reported as compatible; want a break naming var Threshold and its inferred type change")
		}
		if !mentionsBreak(got, "Threshold") {
			t.Fatalf("break for inferred type change of var Threshold not reported; got %v", got)
		}
	})

	t.Run("imported type identity change is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod":         mod,
			"api.go":         "package m\n\nimport \"example.com/m/alpha\"\n\nfunc Make() alpha.Coder { return alpha.Coder{Name: \"x\"} }\n",
			"alpha/alpha.go": "package alpha\n\ntype Coder struct {\n\tName string\n}\n",
			"beta/beta.go":   "package beta\n\ntype Coder struct {\n\tTitle string\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod":         mod,
			"api.go":         "package m\n\nimport \"example.com/m/beta\"\n\nfunc Make() beta.Coder { return beta.Coder{Title: \"x\"} }\n",
			"alpha/alpha.go": "package alpha\n\ntype Coder struct {\n\tName string\n}\n",
			"beta/beta.go":   "package beta\n\ntype Coder struct {\n\tTitle string\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			t.Fatalf("func Make result type identity changed from alpha.Coder to beta.Coder reported as compatible; want a break naming both identities")
		}
		if !mentionsBreak(got, "Make") || !mentionsBreak(got, "alpha.Coder") || !mentionsBreak(got, "beta.Coder") {
			t.Fatalf("break naming func Make identity change alpha.Coder -> beta.Coder not reported; got %v", got)
		}
	})

	t.Run("alias-retargeted imported identity is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod":       mod,
			"api.go":       "package m\n\nimport adep \"example.com/m/a/dep\"\n\ntype Value = adep.Value\n\nfunc Make() Value { return Value{Payload: \"x\"} }\n",
			"a/dep/dep.go": "package dep\n\ntype Value struct {\n\tPayload string\n}\n",
			"b/dep/dep.go": "package dep\n\ntype Value struct {\n\tPayload string\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod":       mod,
			"api.go":       "package m\n\nimport bdep \"example.com/m/b/dep\"\n\ntype Value = bdep.Value\n\nfunc Make() Value { return Value{Payload: \"x\"} }\n",
			"a/dep/dep.go": "package dep\n\ntype Value struct {\n\tPayload string\n}\n",
			"b/dep/dep.go": "package dep\n\ntype Value struct {\n\tPayload string\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			t.Fatalf("alias Value retargeted from example.com/m/a/dep.Value to example.com/m/b/dep.Value reported as compatible; want a break naming both imported identities")
		}
		if !mentionsBreak(got, "example.com/m/a/dep.Value") || !mentionsBreak(got, "example.com/m/b/dep.Value") {
			t.Fatalf("break naming alias identity change example.com/m/a/dep.Value -> example.com/m/b/dep.Value not reported; got %v", got)
		}
	})

	t.Run("additive keyed struct growth is compatible", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\ntype Event struct {\n\tKind string\n}\n\nfunc Emit(e Event) {}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\ntype Event struct {\n\tKind string\n\tAt   string\n}\n\nfunc Emit(e Event) {}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("addition of keyed field At to struct Event reported as breaking: %v; want keyed additive field growth accepted", got)
		}
	})

	t.Run("release.api-check-policy-current", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\ntype Event struct {\n\tKind string\n}\n\nfunc floor() int { return 1 }\n\nvar Threshold = floor()\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\ntype Event struct {\n\tKind string\n\tAt   string\n}\n\nfunc floor() int64 { return 1 }\n\nvar Threshold = floor()\n",
		})
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !mentionsBreak(got, "Threshold") {
			t.Fatalf("diffTrees = %v, want only Threshold inferred-type break (additive Event.At allowed)", got)
		}
	})

	t.Run("variadic to slice and reverse are breaking", func(t *testing.T) {
		variadic := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nfunc Sum(xs ...int) int { return len(xs) }\n",
		})
		sliced := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nfunc Sum(xs []int) int { return len(xs) }\n",
		})
		compileTree(t, variadic)
		compileTree(t, sliced)
		if got, err := diffTrees(variadic, variadic); err != nil || len(got) != 0 {
			t.Fatalf("identical variadic: got %v, err %v", got, err)
		}
		if got, err := diffTrees(variadic, sliced); err != nil || !mentionsBreak(got, "Sum") {
			t.Fatalf("variadic -> slice: got %v, err %v", got, err)
		}
		if got, err := diffTrees(sliced, variadic); err != nil || !mentionsBreak(got, "Sum") {
			t.Fatalf("slice -> variadic: got %v, err %v", got, err)
		}
	})

	t.Run("type parameter constraints, counts, and renames", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nfunc Id[T any](v T) T { return v }\n\ntype Box[T any] struct { Value T }\n",
		})
		renamed := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nfunc Id[U any](v U) U { return v }\n\ntype Box[U any] struct { Value U }\n",
		})
		tighter := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nfunc Id[T comparable](v T) T { return v }\n\ntype Box[T comparable] struct { Value T }\n",
		})
		arity := writeTree(t, map[string]string{
			"go.mod": mod,
			"api.go": "package m\n\nfunc Id[T any, U any](v T, _ U) T { return v }\n\ntype Box[T any, U any] struct { Value T; Extra U }\n",
		})
		for _, dir := range []string{base, renamed, tighter, arity} {
			compileTree(t, dir)
		}
		if got, err := diffTrees(base, renamed); err != nil || len(got) != 0 {
			t.Fatalf("pure type-param rename reported breaking: %v (err=%v)", got, err)
		}
		got, err := diffTrees(base, tighter)
		if err != nil || !mentionsBreak(got, "Id") || !mentionsBreak(got, "Box") {
			t.Fatalf("constraint tightening: got %v, err %v", got, err)
		}
		got, err = diffTrees(base, arity)
		if err != nil || !mentionsBreak(got, "Id") || !mentionsBreak(got, "Box") {
			t.Fatalf("type-param count change: got %v, err %v", got, err)
		}
	})

	t.Run("generic handle growth and constraint tightening", func(t *testing.T) {
		const gohanMod = "module github.com/victorzhuk/gohan\n\ngo 1.27\n"
		base := writeTree(t, map[string]string{
			"go.mod":       gohanMod,
			"core/flow.go": "package gohan\n\ntype Flow[In, Out any] interface { Invoke(In) (Out, error) }\n",
		})
		grown := writeTree(t, map[string]string{
			"go.mod":       gohanMod,
			"core/flow.go": "package gohan\n\ntype Flow[In, Out any] interface { Invoke(In) (Out, error); Resume(string) (Out, error) }\n",
		})
		tighter := writeTree(t, map[string]string{
			"go.mod":       gohanMod,
			"core/flow.go": "package gohan\n\ntype Flow[In comparable, Out any] interface { Invoke(In) (Out, error) }\n",
		})
		for _, dir := range []string{base, grown, tighter} {
			compileTree(t, dir)
		}
		if got, err := diffTrees(base, grown); err != nil || len(got) != 0 {
			t.Fatalf("additive Flow growth reported breaking: %v (err=%v)", got, err)
		}
		if got, err := diffTrees(base, tighter); err != nil || !mentionsBreak(got, "Flow") {
			t.Fatalf("Flow constraint tightening not reported: %v (err=%v)", got, err)
		}
	})

	t.Run("build tags filter inactive files", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod":    mod,
			"active.go": "package m\n\nfunc Value() int { return 1 }\n",
			"ignore.go": "//go:build ignore\n\npackage m\n\nfunc Value() string { return \"x\" }\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod":    mod,
			"active.go": "package m\n\nfunc Value() int { return 2 }\n",
		})
		compileTree(t, head)
		if got, err := diffTrees(base, head); err != nil || len(got) != 0 {
			t.Fatalf("ignored build-tag file broke diffTrees: got %v, err %v", got, err)
		}
	})
}
