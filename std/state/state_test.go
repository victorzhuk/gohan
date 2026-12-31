package state

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type demoState struct {
	Query   string            `json:"query"`
	Filters map[string]string `json:"filters"`
	Count   int               `json:"count"`
	When    time.Time         `json:"when"`
	Hidden  string            `json:"-"`
}

func runSharedStateVersioned(t *testing.T) {
	t.Helper()
	// SetSharedState is called twice against the same session state; the
	// caller (core) owns the counter, this package versions each computed
	// patch, and every update carries exactly one StateChanged.
	var (
		prev    any
		version int64
		events  []types.StateChanged
	)
	first := demoState{Query: "invoices", Count: 0, When: time.Unix(0, 0).UTC()}
	for _, next := range []demoState{
		first,
		{Query: "invoices", Count: 3, When: time.Unix(0, 0).UTC()},
	} {
		version++
		sc, err := Update(version, prev, next)
		if err != nil {
			t.Fatalf("update %d: %v", version, err)
		}
		events = append(events, sc)
		prev = next
	}
	if len(events) != 2 {
		t.Fatalf("got %d StateChanged events, want 2", len(events))
	}
	if events[0].Version != 1 || events[1].Version != 2 {
		t.Fatalf("versions %d then %d, want monotonically increasing 1, 2", events[0].Version, events[1].Version)
	}
	if p := events[0].Patch; len(p) != 1 || p[0].Op != "replace" || p[0].Path != "" {
		t.Fatalf("first update patch %+v, want one replace of the document", p)
	}
	patch := events[1].Patch
	if len(patch) != 1 || patch[0].Op != "replace" || patch[0].Path != "/count" || patch[0].Value != json.Number("3") {
		t.Fatalf("second update patch %+v, want one replace of /count", patch)
	}
}

func TestStatePatch(t *testing.T) {
	t.Run("working-state.shared-state-versioned", runSharedStateVersioned)

	t.Run("key-wise-add-remove-replace", func(t *testing.T) {
		prev := map[string]any{"a": 1, "b": 2, "c": 3}
		next := map[string]any{"b": 2, "c": 30, "d": 4}
		ops, err := Patch(prev, next)
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{
			{Op: "remove", Path: "/a"},
			{Op: "add", Path: "/d", Value: json.Number("4")},
			{Op: "replace", Path: "/c", Value: json.Number("30")},
		}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("pointer-escaping", func(t *testing.T) {
		ops, err := Patch(map[string]any{}, map[string]any{"a/b~c": 1})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		if len(ops) != 1 || ops[0].Path != "/a~1b~0c" {
			t.Fatalf("path %q, want /a~1b~0c", ops[0].Path)
		}
	})

	t.Run("object-to-scalar-replaces", func(t *testing.T) {
		ops, err := Patch(map[string]any{"x": map[string]any{"a": 1}}, map[string]any{"x": "gone"})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{{Op: "replace", Path: "/x", Value: "gone"}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("array-to-object-replaces", func(t *testing.T) {
		ops, err := Patch(map[string]any{"x": []any{1}}, map[string]any{"x": map[string]any{"a": 1}})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{{Op: "replace", Path: "/x", Value: map[string]any{"a": json.Number("1")}}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("scalar-to-object-replaces", func(t *testing.T) {
		ops, err := Patch(map[string]any{"x": "s"}, map[string]any{"x": map[string]any{"a": 1}})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{{Op: "replace", Path: "/x", Value: map[string]any{"a": json.Number("1")}}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("null-to-object-replaces", func(t *testing.T) {
		ops, err := Patch(map[string]any{"x": nil}, map[string]any{"x": map[string]any{"a": 1}})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{{Op: "replace", Path: "/x", Value: map[string]any{"a": json.Number("1")}}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("nested-nil-to-object-replaces", func(t *testing.T) {
		prev := map[string]any{"x": map[string]any{"y": nil}}
		next := map[string]any{"x": map[string]any{"y": map[string]any{"a": 1}}}
		ops, err := Patch(prev, next)
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{{Op: "replace", Path: "/x/y", Value: map[string]any{"a": json.Number("1")}}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("null-to-empty-object-replaces", func(t *testing.T) {
		ops, err := Patch(map[string]any{"x": nil}, map[string]any{"x": map[string]any{}})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{{Op: "replace", Path: "/x", Value: map[string]any{}}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("nested-and-array-whole", func(t *testing.T) {
		prev := map[string]any{"tags": []any{"x", "y"}, "meta": map[string]any{"n": 1}}
		next := map[string]any{"tags": []any{"x", "z"}, "meta": map[string]any{"n": 1}}
		ops, err := Patch(prev, next)
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{{Op: "replace", Path: "/tags", Value: []any{"x", "z"}}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("int64-preserved-exactly", func(t *testing.T) {
		prev := map[string]any{"n": int64(1)}
		next := map[string]any{"n": int64(9007199254740993)}
		ops, err := Patch(prev, next)
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		want := []types.PatchOp{{Op: "replace", Path: "/n", Value: json.Number("9007199254740993")}}
		if !reflect.DeepEqual(ops, want) {
			t.Fatalf("ops %+v, want %+v", ops, want)
		}
	})

	t.Run("equal-is-empty-patch", func(t *testing.T) {
		ops, err := Patch(map[string]any{"a": 1}, map[string]any{"a": 1})
		if err != nil {
			t.Fatalf("Patch: %v", err)
		}
		if len(ops) != 0 {
			t.Fatalf("ops %+v, want none", ops)
		}
	})

	t.Run("unserialisable-is-error", func(t *testing.T) {
		if _, err := Patch(map[string]any{}, map[string]any{"a": make(chan int)}); err == nil {
			t.Fatal("want error for unserialisable value")
		}
	})

	t.Run("unserialisable-previous-is-error", func(t *testing.T) {
		if _, err := Patch(make(chan int), map[string]any{}); err == nil {
			t.Fatal("want error for unserialisable previous value")
		}
	})
}

// TestSharedStateVersioned aliases the scenario test under the name the
// chunk's verify command selects.
func TestSharedStateVersioned(t *testing.T) {
	t.Run("working-state.shared-state-versioned", runSharedStateVersioned)
}
