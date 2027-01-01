package otel

import (
	"sync"
	"sync/atomic"
	"testing"
)

func TestInstrumentReservation(t *testing.T) {
	t.Run("telemetry.max-instruments-atomic-reservation", func(t *testing.T) {
		var seen sync.Map
		var count atomic.Int64
		claimed, reserved := claimNameReserved(&seen, &count, 1, "a")
		if !claimed || !reserved || count.Load() != 1 {
			t.Fatalf("first claim = (%v, %v) count %d, want (true, true) 1", claimed, reserved, count.Load())
		}
		claimed, reserved = claimNameReserved(&seen, &count, 1, "b")
		if claimed || reserved || count.Load() != 1 {
			t.Fatalf("second claim = (%v, %v) count %d, want (false, false) 1", claimed, reserved, count.Load())
		}
		releaseName(&seen, &count, "a")
		if count.Load() != 0 {
			t.Fatalf("count after release = %d, want 0", count.Load())
		}
		claimed, reserved = claimNameReserved(&seen, &count, 1, "b")
		if !claimed || !reserved || count.Load() != 1 {
			t.Fatalf("claim after release = (%v, %v) count %d, want (true, true) 1", claimed, reserved, count.Load())
		}
	})
}
