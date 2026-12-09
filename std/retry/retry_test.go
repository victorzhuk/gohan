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
			next := RetryAfter(WithMaxRetries(1), WithMaxBackoff(10*time.Second))(rec.model([]error{transientErr(5 * time.Second), nil}, 0))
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

	t.Run("exponential-provider-delay-capped", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			start := time.Now()
			next := Exponential(
				WithProviderDelay(),
				WithMaxRetries(1),
				WithMaxBackoff(500*time.Millisecond),
			)(rec.model([]error{transientErr(5 * time.Second), nil}, 0))
			if _, err := consume(next); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if waited := time.Since(start); waited != 500*time.Millisecond {
				t.Fatalf("waited %v, want the 500ms cap, not the 5s provider delay", waited)
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
		})
	})

	t.Run("exponential-provider-delay-below-cap", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			start := time.Now()
			next := Exponential(
				WithProviderDelay(),
				WithMaxRetries(1),
				WithMaxBackoff(10*time.Second),
				WithBackoff(10*time.Millisecond),
			)(rec.model([]error{transientErr(3 * time.Second), nil}, 0))
			if _, err := consume(next); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if waited := time.Since(start); waited != 3*time.Second {
				t.Fatalf("waited %v, want the 3s provider delay instead of the exponential wait", waited)
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
		})
	})

	t.Run("exponential-provider-delay-absent-keeps-schedule", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			start := time.Now()
			var marks []time.Duration
			rec := recording{attempt: func() {
				attempts++
				marks = append(marks, time.Since(start))
			}}
			next := Exponential(
				WithProviderDelay(),
				WithMaxRetries(2),
				WithBackoff(10*time.Millisecond),
			)(rec.model([]error{transientErr(0), transientErr(0), nil}, 0))
			if _, err := consume(next); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if attempts != 3 {
				t.Fatalf("attempts = %d, want 3", attempts)
			}
			if len(marks) != 3 || marks[1]-marks[0] != 10*time.Millisecond || marks[2]-marks[1] != 20*time.Millisecond {
				t.Fatalf("attempt marks %v, want the exponential 10ms then 20ms waits", marks)
			}
		})
	})

	t.Run("exponential-default-ignores-provider-delay", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var attempts int
			rec := recording{attempt: func() { attempts++ }}
			start := time.Now()
			next := Exponential(
				WithMaxRetries(1),
				WithBackoff(10*time.Millisecond),
			)(rec.model([]error{transientErr(5 * time.Second), nil}, 0))
			if _, err := consume(next); err != nil {
				t.Fatalf("consume: %v", err)
			}
			if waited := time.Since(start); waited != 10*time.Millisecond {
				t.Fatalf("waited %v, want the 10ms exponential wait, ignoring the 5s provider delay", waited)
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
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

	t.Run("model.retry-after-capped", func(t *testing.T) {
		t.Run("provider delay above cap", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts int
				rec := recording{attempt: func() { attempts++ }}
				start := time.Now()
				next := RetryAfter(
					WithMaxRetries(1),
					WithMaxBackoff(500*time.Millisecond),
				)(rec.model([]error{transientErr(5 * time.Second), nil}, 0))
				if _, err := consume(next); err != nil {
					t.Fatalf("consume: %v", err)
				}
				if waited := time.Since(start); waited != 500*time.Millisecond {
					t.Fatalf("waited %v, want the 500ms cap, not the 5s provider delay", waited)
				}
				if attempts != 2 {
					t.Fatalf("attempts = %d, want 2", attempts)
				}
			})
		})

		t.Run("provider delay below cap", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts int
				rec := recording{attempt: func() { attempts++ }}
				start := time.Now()
				next := RetryAfter(
					WithMaxRetries(1),
					WithMaxBackoff(10*time.Second),
				)(rec.model([]error{transientErr(3 * time.Second), nil}, 0))
				if _, err := consume(next); err != nil {
					t.Fatalf("consume: %v", err)
				}
				if waited := time.Since(start); waited != 3*time.Second {
					t.Fatalf("waited %v, want the provider delay below the cap", waited)
				}
				if attempts != 2 {
					t.Fatalf("attempts = %d, want 2", attempts)
				}
			})
		})

		t.Run("deadline equals capped wait", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts int
				rec := recording{attempt: func() { attempts++ }}
				first := transientErr(5 * time.Second)
				next := RetryAfter(
					WithMaxRetries(3),
					WithMaxBackoff(time.Second),
				)(rec.model([]error{first}, 0))
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				start := time.Now()
				_, err := consumeCtx(ctx, next)
				if attempts != 1 {
					t.Fatalf("attempts = %d, want 1 (capped wait reaches the deadline)", attempts)
				}
				if err != first {
					t.Fatalf("err = %v, want the attempt error surfaced unchanged", err)
				}
				if waited := time.Since(start); waited != 0 {
					t.Fatalf("waited %v, want no fake time advance past the deadline check", waited)
				}
				if ctx.Err() != nil {
					t.Fatalf("ctx.Err() = %v, want the deadline untouched", ctx.Err())
				}
			})
		})

		t.Run("deadline below capped wait", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts int
				rec := recording{attempt: func() { attempts++ }}
				first := transientErr(5 * time.Second)
				next := RetryAfter(
					WithMaxRetries(3),
					WithMaxBackoff(time.Second),
				)(rec.model([]error{first}, 0))
				ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
				defer cancel()
				start := time.Now()
				_, err := consumeCtx(ctx, next)
				if attempts != 1 {
					t.Fatalf("attempts = %d, want 1 (capped wait exceeds the deadline)", attempts)
				}
				if err != first {
					t.Fatalf("err = %v, want the attempt error surfaced unchanged", err)
				}
				if waited := time.Since(start); waited != 0 {
					t.Fatalf("waited %v, want no fake time advance past the deadline check", waited)
				}
				if ctx.Err() != nil {
					t.Fatalf("ctx.Err() = %v, want the deadline untouched", ctx.Err())
				}
			})
		})

		t.Run("zero max normalizes to default", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts int
				rec := recording{attempt: func() { attempts++ }}
				start := time.Now()
				next := RetryAfter(
					WithMaxRetries(1),
					WithMaxBackoff(0),
				)(rec.model([]error{transientErr(10 * time.Second), nil}, 0))
				if _, err := consume(next); err != nil {
					t.Fatalf("consume: %v", err)
				}
				if waited := time.Since(start); waited != DefaultMaxBackoff {
					t.Fatalf("waited %v, want the documented default %v", waited, DefaultMaxBackoff)
				}
				if attempts != 2 {
					t.Fatalf("attempts = %d, want 2", attempts)
				}
			})
		})

		t.Run("negative max normalizes to default", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts int
				rec := recording{attempt: func() { attempts++ }}
				start := time.Now()
				next := RetryAfter(
					WithMaxRetries(1),
					WithMaxBackoff(-time.Second),
				)(rec.model([]error{transientErr(10 * time.Second), nil}, 0))
				if _, err := consume(next); err != nil {
					t.Fatalf("consume: %v", err)
				}
				if waited := time.Since(start); waited != DefaultMaxBackoff {
					t.Fatalf("waited %v, want the documented default %v", waited, DefaultMaxBackoff)
				}
				if attempts != 2 {
					t.Fatalf("attempts = %d, want 2", attempts)
				}
			})
		})

		t.Run("expiry during attempt does not restart", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var attempts int
				rec := recording{attempt: func() {
					attempts++
					if attempts == 2 {
						time.Sleep(time.Second)
					}
				}}
				expired := transientErr(0)
				next := RetryAfter(WithMaxRetries(2))(
					rec.model([]error{transientErr(0), expired}, 0),
				)
				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				defer cancel()
				_, err := consumeCtx(ctx, next)
				if attempts != 2 {
					t.Fatalf("attempts = %d, want 2 (an expired ctx must not start a third)", attempts)
				}
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("err = %v, want the deadline cause, not the provider error", err)
				}
			})
		})

		t.Run("cancel during attempt does not restart", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				var attempts int
				rec := recording{attempt: func() {
					attempts++
					if attempts == 2 {
						cancel()
					}
				}}
				expired := transientErr(0)
				next := RetryAfter(WithMaxRetries(2))(
					rec.model([]error{transientErr(0), expired}, 0),
				)
				_, err := consumeCtx(ctx, next)
				if attempts != 2 {
					t.Fatalf("attempts = %d, want 2 (a cancelled ctx must not start a third attempt)", attempts)
				}
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("err = %v, want the cancellation cause, not the provider error", err)
				}
			})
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

// TestTerminalErrorChunk pins the terminal chunk an adapter reports a
// measured failure on: it rides the error that this attempt surfaces and
// never the error a retried attempt leaves behind.
func TestTerminalErrorChunk(t *testing.T) {
	t.Run("surfaced attempt keeps its usage chunk", func(t *testing.T) {
		usage := &types.Usage{InputTokens: 7}
		me := classErr(types.ClassPermanent)
		model := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
			return func(yield func(types.ModelChunk, error) bool) {
				yield(types.ModelChunk{Usage: usage}, me)
			}
		}
		var (
			gotChunk types.ModelChunk
			gotErr   error
		)
		for c, err := range Exponential(WithMaxRetries(2))(model)(context.Background(), types.ModelRequest{}) {
			if err != nil {
				gotChunk, gotErr = c, err
				break
			}
		}
		if gotErr != me {
			t.Fatalf("err = %v, want the attempt error surfaced unchanged", gotErr)
		}
		if gotChunk.Usage != usage {
			t.Fatalf("terminal usage = %v, want the attempt's measurement", gotChunk.Usage)
		}
	})

	t.Run("retried attempt's usage stays behind", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			failed := &types.Usage{InputTokens: 900}
			served := &types.Usage{InputTokens: 10}
			calls := 0
			model := func(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
				return func(yield func(types.ModelChunk, error) bool) {
					calls++
					if calls == 1 {
						yield(types.ModelChunk{Usage: failed}, transientErr(0))
						return
					}
					yield(types.ModelChunk{Usage: served}, nil)
				}
			}
			rec, err := consume(Exponential(WithMaxRetries(1), WithBackoff(time.Millisecond))(model))
			if err != nil {
				t.Fatalf("consume: %v", err)
			}
			if len(rec.chunks) != 1 || rec.chunks[0].Usage != served {
				t.Fatalf("chunks = %v, want only the serving attempt's usage", rec.chunks)
			}
		})
	})
}
