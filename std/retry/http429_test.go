package retry

import (
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

func TestHTTP429RetryOption(t *testing.T) {
	t.Run("chains.http-429-retry-opt-in", func(t *testing.T) {
		for _, test := range []struct {
			name     string
			optIn    bool
			status   int
			class    types.ErrorClass
			chunks   int
			attempts int
		}{
			{"default", false, http.StatusTooManyRequests, types.ClassRateLimited, 0, 1},
			{"retry 429", true, http.StatusTooManyRequests, types.ClassRateLimited, 0, 2},
			{"reject other HTTP", true, http.StatusBadRequest, types.ClassRateLimited, 0, 1},
			{"reject permanent", true, http.StatusTooManyRequests, types.ClassPermanent, 0, 1},
			{"reject stream quota", true, 0, types.ClassRateLimited, 0, 1},
			{"reject after chunk", true, http.StatusTooManyRequests, types.ClassRateLimited, 1, 1},
		} {
			t.Run(test.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var attempts int
					record := recording{attempt: func() { attempts++ }}
					failure := &types.ModelError{Class: test.class, Status: test.status}
					opts := []Option{WithMaxRetries(1), WithBackoff(time.Millisecond)}
					if test.optIn {
						opts = append(opts, WithHTTP429Retry())
					}
					_, err := consume(Exponential(opts...)(record.model([]error{failure}, test.chunks)))
					if attempts != test.attempts || (err == nil) != (test.attempts == 2) {
						t.Fatalf("attempts=%d, error=%v, expected %d attempts", attempts, err, test.attempts)
					}
				})
			})
		}
		t.Run("honor provider delay", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				record := recording{attempt: func() {}}
				failure := &types.ModelError{
					Class: types.ClassRateLimited, Status: http.StatusTooManyRequests, RetryAfter: time.Second,
				}
				retry := RetryAfter(WithHTTP429Retry(), WithMaxRetries(1), WithBackoff(time.Millisecond))
				start := time.Now()
				_, err := consume(retry(record.model([]error{failure}, 0)))
				if err != nil || time.Since(start) != time.Second {
					t.Fatalf("retry delay = %s, error = %v", time.Since(start), err)
				}
			})
		})
	})
}
