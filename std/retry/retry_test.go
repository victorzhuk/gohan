package retry

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

func transientErr(after time.Duration) error {
	return &types.ModelError{Class: types.ClassTransient, Provider: "test", RetryAfter: after}
}

func classErr(class types.ErrorClass) error {
	return &types.ModelError{Class: class, Provider: "test"}
}

// recording captures what the consumer sees and counts upstream attempts.
type recording struct {
	chunks  []types.ModelChunk
	err     error
	attempt func()
}

func (r *recording) model(errs []error, chunksPerAttempt int) types.ModelFunc {
	n := 0
	return func(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			r.attempt()
			if n >= len(errs) {
				for range chunksPerAttempt {
					if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "ok"}, nil) {
						return
					}
				}
				return
			}
			err := errs[n]
			n++
			for range chunksPerAttempt {
				if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "partial"}, nil) {
					return
				}
			}
			yield(types.ModelChunk{}, err)
		}
	}
}

func consume(next types.ModelFunc) (recording, error) {
	rec := recording{}
	next(context.Background(), types.ModelRequest{})(func(c types.ModelChunk, err error) bool {
		if err != nil {
			rec.err = err
			return false
		}
		rec.chunks = append(rec.chunks, c)
		return true
	})
	return rec, rec.err
}

func TestRetryPolicy(t *testing.T) {
	t.Run("model.5xx-retries-then-fails-over", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			next := Exponential(
				WithMaxRetries(2),
				WithBackoff(time.Millisecond),
			)(rec.model([]error{transientErr(0), transientErr(0), transientErr(0)}, 0))
			_, err := consume(next)
			if attempts != 3 {
				t.Fatalf("attempts = %d, want 3 (initial + 2 retries)", attempts)
			}
			me, _ := errors.AsType[*types.ModelError](err)
			if me == nil || me.Class != types.ClassTransient {
				t.Fatalf("err = %v, want ClassTransient ModelError", err)
			}
		})
	})

	t.Run("chains.no-retry-after-first-chunk", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			next := Exponential(WithMaxRetries(5))(rec.model([]error{transientErr(0)}, 2))
			got, err := consume(next)
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1 after first chunk", attempts)
			}
			if len(got.chunks) != 2 {
				t.Fatalf("chunks = %d, want 2 (one per attempt, buffered then surfaced)", len(got.chunks))
			}
			me, _ := errors.AsType[*types.ModelError](err)
			if me == nil || me.Class != types.ClassTransient {
				t.Fatalf("err = %v, want transient surfaced", err)
			}
		})
	})

	t.Run("retry-after-honours-provider-delay", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			start := time.Now()
			next := RetryAfter(WithMaxRetries(1))(rec.model([]error{transientErr(5 * time.Second), nil}, 0))
			if _, err := consume(next); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if waited := time.Since(start); waited != 5*time.Second {
				t.Fatalf("waited %v, want 5s from RetryAfter", waited)
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
		})
	})

	t.Run("retry-after-falls-back-to-base-backoff", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			rec := recording{attempt: func() {}}
			start := time.Now()
			next := RetryAfter(WithMaxRetries(1))(rec.model([]error{transientErr(0), nil}, 0))
			if _, err := consume(next); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if waited := time.Since(start); waited != DefaultBackoff {
				t.Fatalf("waited %v, want default backoff %v", waited, DefaultBackoff)
			}
		})
	})

	t.Run("class-table", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			class        types.ErrorClass
			wantAttempts int
		}{
			{"transient retried", types.ClassTransient, 3},
			{"permanent not retried", types.ClassPermanent, 1},
			{"auth not retried", types.ClassAuth, 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var attempts int
					rec := recording{attempt: func() { attempts++ }}
					next := Exponential(WithMaxRetries(2), WithBackoff(time.Millisecond))(
						rec.model([]error{classErr(tc.class), classErr(tc.class), classErr(tc.class)}, 0))
					_, err := consume(next)
					if attempts != tc.wantAttempts {
						t.Fatalf("class %d: attempts = %d, want %d", tc.class, attempts, tc.wantAttempts)
					}
					me, _ := errors.AsType[*types.ModelError](err)
					if me == nil || me.Class != tc.class {
						t.Fatalf("class %d: err = %v, want surfaced unchanged", tc.class, err)
					}
				})
			})
		}
	})

	t.Run("rate-limited-never-retried", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			next := Exponential(WithMaxRetries(3))(rec.model([]error{classErr(types.ClassRateLimited)}, 0))
			_, err := consume(next)
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1 (rate limited never retried)", attempts)
			}
			me, _ := errors.AsType[*types.ModelError](err)
			if me == nil || me.Class != types.ClassRateLimited {
				t.Fatalf("err = %v, want ClassRateLimited surfaced", err)
			}
		})
	})

	t.Run("context-cancel-cancels-wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			next := Exponential(WithMaxRetries(2), WithBackoff(time.Hour))(rec.model([]error{transientErr(0)}, 0))
			time.AfterFunc(50*time.Millisecond, cancel)
			done := make(chan error, 1)
			go func() {
				_, err := consumeCtx(ctx, next)
				done <- err
			}()
			err := <-done
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1 (cancelled during wait)", attempts)
			}
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v, want context.Canceled", err)
			}
		})
	})
}

func consumeCtx(ctx context.Context, next types.ModelFunc) ([]types.ModelChunk, error) {
	var chunks []types.ModelChunk
	var err error
	next(ctx, types.ModelRequest{})(func(c types.ModelChunk, e error) bool {
		if e != nil {
			err = e
			return false
		}
		chunks = append(chunks, c)
		return true
	})
	return chunks, err
}

// TestRetryCallerCancel pins the cancellation short-circuit: the caller's
// cause wrapped in a retryable model error is the caller's verdict, so the
// attempt error surfaces unchanged and no second attempt runs, even though
// the wrapped class is retryable.
func TestRetryCallerCancel(t *testing.T) {
	cause := fmt.Errorf("caller stopped waiting: %w", transientErr(0))
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	defer cancel(nil)

	attemptErr := fmt.Errorf("stream failed: %w", cause)
	var attempts int
	rec := recording{attempt: func() { attempts++ }}
	next := Exponential(WithMaxRetries(3), WithBackoff(time.Hour))(
		rec.model([]error{attemptErr, errors.New("poisoned second attempt")}, 0))
	_, err := consumeCtx(ctx, next)
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1 on a caller cancellation", attempts)
	}
	if err != attemptErr {
		t.Fatalf("err = %v, want the attempt error surfaced unchanged", err)
	}
	if !errors.Is(err, cause) {
		t.Fatalf("err = %v, want it to carry the caller's cause %v", err, cause)
	}
}

// The first chunk reaches the consumer while the attempt is still running:
// chunks stream, they are not held until the attempt ends.
func TestFirstChunkStreamsBeforeAttemptEnds(t *testing.T) {
	release := make(chan struct{})
	model := func(_ context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
		return func(yield func(types.ModelChunk, error) bool) {
			if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "early"}, nil) {
				return
			}
			<-release
			yield(types.ModelChunk{}, transientErr(0))
		}
	}
	var got []types.ModelChunk
	var err error
	closed := false
	next := Exponential(WithMaxRetries(2))(model)
	next(context.Background(), types.ModelRequest{})(func(c types.ModelChunk, e error) bool {
		if e != nil {
			err = e
			return false
		}
		if !closed {
			closed = true
			close(release)
		}
		got = append(got, c)
		return true
	})
	if !closed {
		t.Fatal("consumer never saw a chunk, the first chunk was buffered")
	}
	if len(got) != 1 || got[0].Delta != "early" {
		t.Fatalf("chunks = %v, want the streamed first chunk", got)
	}
	me, _ := errors.AsType[*types.ModelError](err)
	if me == nil || me.Class != types.ClassTransient {
		t.Fatalf("err = %v, want the post-chunk failure surfaced, not retried", err)
	}
}
