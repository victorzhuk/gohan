package chains

import (
	"context"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestAttempt(t *testing.T) {
	t.Run("served-reports-false-before-the-first-serve", func(t *testing.T) {
		a := NewAttempt()
		if _, ok := a.Served(); ok {
			t.Fatal("a fresh record reported a served endpoint")
		}
		a.Serve(types.ModelProfile{Name: "b", Pricing: types.Pricing{Input: 2}})
		got, ok := a.Served()
		if !ok || got.Name != "b" {
			t.Fatalf("served = %v ok = %v, want the serving profile", got, ok)
		}
	})

	t.Run("meter-marks-the-record", func(t *testing.T) {
		a := NewAttempt()
		if a.Metered() {
			t.Fatal("a fresh record reported metered")
		}
		a.Meter()
		if !a.Metered() {
			t.Fatal("Meter left the record unmetered")
		}
	})

	t.Run("context-round-trip", func(t *testing.T) {
		if _, ok := AttemptFrom(context.Background()); ok {
			t.Fatal("a bare context reported an attempt record")
		}
		a := NewAttempt()
		got, ok := AttemptFrom(WithAttempt(context.Background(), a))
		if !ok || got != a {
			t.Fatalf("AttemptFrom = %v ok = %v, want the carried record", got, ok)
		}
	})
}
