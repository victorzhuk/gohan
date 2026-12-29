package stores_test

import (
	"reflect"
	"slices"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
)

var (
	_ gohan.SessionControlReader             = (*stores.MemorySessionLog)(nil)
	_ gohan.SessionControlWriter             = (*stores.MemorySessionLog)(nil)
	_ stores.ConditionalSessionControlWriter = (*stores.MemorySessionLog)(nil)
	_ stores.SessionEraser                   = (*stores.MemorySessionLog)(nil)
	_ stores.ErasureCompleter                = (*stores.MemorySessionLog)(nil)
	_ stores.GenerationSessionEraser         = (*stores.MemorySessionLog)(nil)
	_ stores.GenerationErasureCompleter      = (*stores.MemorySessionLog)(nil)
)

func TestFrozenPortMethodSets(t *testing.T) {
	t.Run("stores.fenced-control-and-erasure-optional", func(t *testing.T) {
		checkMethodSet(t, reflect.TypeOf((*stores.SessionLog)(nil)).Elem(),
			"Append", "Delete", "Load", "Purge")
		checkMethodSet(t, reflect.TypeOf((*stores.Runs)(nil)).Elem(),
			"AckNotice", "ByOperation", "Drain", "Finish", "Heartbeat", "Notices",
			"Reclaim", "Resuming", "Signal", "Stale", "Start", "Suspend")
		checkMethodSet(t, reflect.TypeOf((*stores.ConditionalSessionControlWriter)(nil)).Elem(),
			"SetControlIf")
		checkMethodSet(t, reflect.TypeOf((*stores.GenerationSessionEraser)(nil)).Elem(),
			"EraseSessionsWithGeneration")
		checkMethodSet(t, reflect.TypeOf((*stores.GenerationErasureCompleter)(nil)).Elem(),
			"CompleteErasureIf")
	})
}

func checkMethodSet(t *testing.T, typ reflect.Type, want ...string) {
	t.Helper()
	got := make([]string, typ.NumMethod())
	for i := range typ.NumMethod() {
		got[i] = typ.Method(i).Name
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s methods = %v, want %v", typ, got, want)
	}
}
