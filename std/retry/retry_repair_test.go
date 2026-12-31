package retry

import (
	"context"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/internal/admission"
)

func TestRetryRepairErrorPreservation(t *testing.T) {
	refusals := []struct {
		name string
		err  error
	}{
		{"admission-sentinel-after-transient-surfaces-transient", admission.ErrAdmissionDenied},
		{"wrapped-admission-sentinel-after-transient-surfaces-transient", fmt.Errorf("gate: %w", admission.ErrAdmissionDenied)},
		{"max-in-flight-limit-after-transient-surfaces-transient", &types.LimitExceededError{Limit: "max_in_flight", Value: 1}},
	}
	for _, tc := range refusals {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := transientErr(0)
				var attempts int
				rec := recording{attempt: func() { attempts++ }}
				next := Exponential(
					WithMaxRetries(2),
					WithBackoff(time.Millisecond),
				)(rec.model([]error{first, tc.err}, 0))
				_, err := consume(next)
				if attempts != 2 {
					t.Fatalf("attempts = %d, want 2", attempts)
				}
				if err != first {
					t.Fatalf("err = %v, want the preserved retryable error %v", err, first)
				}
			})
		})
	}

	t.Run("admission-refusal-without-transient-surfaces-unchanged", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			refusal := admission.ErrAdmissionDenied
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			next := Exponential(
				WithMaxRetries(2),
				WithBackoff(time.Millisecond),
			)(rec.model([]error{refusal}, 0))
			_, err := consume(next)
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1", attempts)
			}
			if err != refusal {
				t.Fatalf("err = %v, want the admission error unchanged", err)
			}
		})
	})

	t.Run("suspension-after-transient-surfaces-unchanged", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			first := transientErr(0)
			suspended := &types.SuspendError{Reason: types.AwaitingControl}
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			next := Exponential(
				WithMaxRetries(2),
				WithBackoff(time.Millisecond),
			)(rec.model([]error{first, suspended}, 0))
			_, err := consume(next)
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
			if err != suspended {
				t.Fatalf("err = %v, want the suspension surfaced unchanged", err)
			}
		})
	})

	t.Run("canceled-attempt-after-transient-surfaces-unchanged", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			first := transientErr(0)
			canceled := fmt.Errorf("attempt stopped: %w", context.Canceled)
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			next := Exponential(
				WithMaxRetries(2),
				WithBackoff(time.Millisecond),
			)(rec.model([]error{first, canceled}, 0))
			_, err := consume(next)
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
			if err != canceled {
				t.Fatalf("err = %v, want the cancellation surfaced unchanged", err)
			}
		})
	})
}

func TestRetryRepairDelays(t *testing.T) {
	t.Run("zero-backoff-does-not-wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			start := time.Now()
			next := Exponential(
				WithMaxRetries(2),
				WithBackoff(0),
			)(rec.model([]error{transientErr(0), transientErr(0), nil}, 0))
			if _, err := consume(next); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if attempts != 3 {
				t.Fatalf("attempts = %d, want 3", attempts)
			}
			if waited := time.Since(start); waited != 0 {
				t.Fatalf("waited %v, want no wait with zero backoff", waited)
			}
		})
	})

	t.Run("exponential-delay-clamps-to-max-backoff", func(t *testing.T) {
		p := policy{backoff: time.Duration(1) << 62, maxBackoff: time.Second}
		if got := exponentialDelay(&types.ModelError{}, 2, p); got != time.Second {
			t.Fatalf("delay = %v, want max backoff %v", got, time.Second)
		}
		if got := exponentialDelay(&types.ModelError{}, 0, p); got != time.Second {
			t.Fatalf("delay = %v, want max backoff %v", got, time.Second)
		}
		p = policy{backoff: time.Nanosecond, maxBackoff: time.Second}
		if got := exponentialDelay(&types.ModelError{}, 63, p); got != time.Second {
			t.Fatalf("delay at large attempt = %v, want max backoff %v", got, time.Second)
		}
	})

	t.Run("retry-after-fallback-capped-at-max-backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			start := time.Now()
			next := RetryAfter(
				WithMaxRetries(1),
				WithBackoff(5*time.Second),
				WithMaxBackoff(500*time.Millisecond),
			)(rec.model([]error{transientErr(0), nil}, 0))
			if _, err := consume(next); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
			if waited := time.Since(start); waited != 500*time.Millisecond {
				t.Fatalf("waited %v, want the 500ms max backoff", waited)
			}
		})
	})
}
