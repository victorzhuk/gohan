package e2b

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// panicBody panics on the first read: a transport explosion inside the
// exec stream.
type panicBody struct{}

func (p *panicBody) Read([]byte) (int, error) { panic("transport exploded") }

func (p *panicBody) Close() error { return nil }

// TestDrainRecoversPanic proves a panic in the reader goroutine becomes a
// frame error, the channel closes exactly once and the reader exits.
func TestDrainRecoversPanic(t *testing.T) {
	t.Parallel()
	body := &panicBody{}
	stream := &execStream{body: body, br: bufio.NewReader(body)}
	frames := make(chan execFrame, 1)
	done := make(chan struct{})
	go stream.drain(frames, done)

	select {
	case f := <-frames:
		if f.err == nil || !strings.Contains(f.err.Error(), "stream reader panic") {
			t.Fatalf("frame err = %v, want a stream reader panic", f.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no frame delivered after the reader panic")
	}

	select {
	case _, ok := <-frames:
		if ok {
			t.Fatal("unexpected frame after the panic error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("frames channel not closed after the reader exited")
	}
}

// drainLimitBytes is the drain contract under test, fixed here
// independently of the production constant so changing the constant alone
// cannot relax this assertion.
const drainLimitBytes = 64 << 10

// finiteBody serves total bytes, then EOF, and records how much was read
// and whether the body closed. Total above the drain limit keeps an
// unbounded-drain regression failing promptly at the assertion instead of
// hanging on a stream that never ends.
type finiteBody struct {
	total  int64
	served int64
	closed bool
}

func (b *finiteBody) Read(p []byte) (int, error) {
	if b.served >= b.total {
		return 0, io.EOF
	}
	n := int64(len(p))
	if b.served+n > b.total {
		n = b.total - b.served
	}
	for i := int64(0); i < n; i++ {
		p[i] = 'x'
	}
	b.served += n
	return int(n), nil
}

func (b *finiteBody) Close() error {
	b.closed = true
	return nil
}

// roundTripFunc answers every request with one fixed transport result.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestDrainBounded(t *testing.T) {
	t.Run("sandbox.e2b-drain-bounded", func(t *testing.T) {
		newHC := func(b *finiteBody) *http.Client {
			return &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: b, Header: http.Header{}}, nil
			})}
		}
		assertBounded := func(t *testing.T, b *finiteBody) {
			t.Helper()
			if b.served > drainLimitBytes {
				t.Fatalf("served %d bytes, drain limit %d", b.served, drainLimitBytes)
			}
			if !b.closed {
				t.Fatal("response body not closed")
			}
		}

		t.Run("client call without output", func(t *testing.T) {
			body := &finiteBody{total: 1 << 20}
			c := &client{baseURL: "http://api.test", apiKey: "k", http: newHC(body)}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := c.kill(ctx, "sbx"); err != nil {
				t.Fatalf("kill: %v", err)
			}
			assertBounded(t, body)
		})

		t.Run("envd put", func(t *testing.T) {
			body := &finiteBody{total: 1 << 20}
			e := &envdClient{base: "http://envd.test", token: "t", http: newHC(body)}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := e.put(ctx, "/tmp/x", strings.NewReader("hi")); err != nil {
				t.Fatalf("put: %v", err)
			}
			assertBounded(t, body)
		})

		t.Run("envd unary", func(t *testing.T) {
			body := &finiteBody{total: 1 << 20}
			e := &envdClient{base: "http://envd.test", token: "t", http: newHC(body)}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := e.unary(ctx, "Start", struct{}{}); err != nil {
				t.Fatalf("unary: %v", err)
			}
			assertBounded(t, body)
		})
	})
}
