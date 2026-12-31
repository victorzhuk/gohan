package std

import (
	"errors"
	"fmt"
	"slices"
	"sort"

	"github.com/victorzhuk/gohan/core/types"
)

// ErrToolFilterWidened reports a filter that returned a tool outside the
// base set: a per-turn filter narrows, it never adds.
var ErrToolFilterWidened = errors.New("gohan.std: tool filter widened the tool set")

// ToolFilter selects the tool subset visible on one turn. It must be
// pure: the same base and turn yield the same subset, which is what makes
// the recomputed set on replay deterministic.
type ToolFilter func(specs []types.ToolSpec, turn int) []types.ToolSpec

// NarrowTools applies filter to base for one turn. The base slice is
// copied, so neither the filter nor the caller can mutate the other's
// backing array. The result is a deterministic subset of base, emitted in
// base order regardless of the order the filter returned. A filter naming
// a tool outside base fails with ErrToolFilterWidened naming the first such
// tool in filter output order.
func NarrowTools(base []types.ToolSpec, filter ToolFilter, turn int) ([]types.ToolSpec, error) {
	if filter == nil {
		return slices.Clone(base), nil
	}
	chosen := make(map[string]struct{}, len(base))
	for _, s := range filter(slices.Clone(base), turn) {
		if !registered(base, s.Name) {
			return nil, fmt.Errorf("%w: %q", ErrToolFilterWidened, s.Name)
		}
		chosen[s.Name] = struct{}{}
	}
	out := make([]types.ToolSpec, 0, len(chosen))
	for _, s := range base {
		if _, ok := chosen[s.Name]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

func registered(specs []types.ToolSpec, name string) bool {
	for _, s := range specs {
		if s.Name == name {
			return true
		}
	}
	return false
}

// ToolSetDrift compares a recorded tool set against the recomputed one.
// A mismatch returns ErrToolSetDrift with the recorded names missing from
// the recomputed set and the recomputed names absent from the recording.
func ToolSetDrift(recorded, recomputed []string) error {
	rec := make(map[string]struct{}, len(recorded))
	for _, n := range recorded {
		rec[n] = struct{}{}
	}
	got := make(map[string]struct{}, len(recomputed))
	for _, n := range recomputed {
		got[n] = struct{}{}
	}
	var missing, extra []string
	for n := range rec {
		if _, ok := got[n]; !ok {
			missing = append(missing, n)
		}
	}
	for n := range got {
		if _, ok := rec[n]; !ok {
			extra = append(extra, n)
		}
	}
	sort.Strings(missing)
	sort.Strings(extra)
	if len(missing) > 0 || len(extra) > 0 {
		return types.ErrToolSetDrift{Missing: missing, Extra: extra}
	}
	return nil
}
