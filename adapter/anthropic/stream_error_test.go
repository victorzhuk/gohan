package anthropic

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

func TestStreamErrorMalformedFrame(t *testing.T) {
	snippet := strings.Repeat("x", 300)
	raw := []byte(`{"error": ` + snippet + `}`)
	var gotErr error
	streamError(raw, func(_ types.ModelChunk, err error) bool {
		gotErr = err
		return false
	})
	if gotErr == nil {
		t.Fatal("streamError() error = nil, want a ModelError")
	}
	var me *types.ModelError
	if !errors.As(gotErr, &me) {
		t.Fatalf("error = %v (%T), want a *types.ModelError", gotErr, gotErr)
	}
	if me.Class != types.ClassPermanent {
		t.Errorf("Class = %v, want ClassPermanent for an undecodable frame", me.Class)
	}
	if me.Provider != providerName {
		t.Errorf("Provider = %q, want %q", me.Provider, providerName)
	}
	msg := me.Err.Error()
	if !strings.Contains(msg, "malformed error frame") {
		t.Errorf("error = %q, want it to name the malformed frame", msg)
	}
	if !strings.Contains(msg, snippet[:32]) {
		t.Errorf("error = %q, want a snippet of the raw frame", msg)
	}
	if strings.Contains(msg, snippet) {
		t.Errorf("error carries the full %d-byte frame, want at most 256 bytes", len(snippet))
	}
	if len(msg) > 400 {
		t.Errorf("error is %d bytes, want the snippet bounded well under the frame size", len(msg))
	}
}

func TestStreamErrorClassifiedFrame(t *testing.T) {
	var gotErr error
	streamError([]byte(`{"type":"error","error":{"type":"insufficient_quota","message":"slow down"}}`), func(_ types.ModelChunk, err error) bool {
		gotErr = err
		return false
	})
	var me *types.ModelError
	if !errors.As(gotErr, &me) {
		t.Fatalf("error = %v (%T), want a *types.ModelError", gotErr, gotErr)
	}
	if me.Class != types.ClassRateLimited {
		t.Errorf("Class = %v, want ClassRateLimited for a decodable rate-limit frame", me.Class)
	}
	if got := me.Err.Error(); got != "slow down" {
		t.Errorf("message = %q, want the provider message", got)
	}
}

// failingBodyTransport serves head as a 200 event stream and then fails
// the body read with err, so the decoder sees a mid-stream transport
// failure.
type failingBodyTransport struct {
	head []byte
	err  error
}

type errBody struct{ err error }

func (b errBody) Read([]byte) (int, error) { return 0, b.err }

func (t *failingBodyTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(io.MultiReader(bytes.NewReader(t.head), errBody{err: t.err})),
		Request:    r,
	}, nil
}

func TestStreamReadErrorClassified(t *testing.T) {
	readBoom := errors.New("connection reset mid-stream")
	tr := &failingBodyTransport{
		head: sse(compMsgStart(), event("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`)),
		err:  readBoom,
	}
	m := newTestModel(t, &captureTransport{}, func(c *Config) { c.Client = &http.Client{Transport: tr} })
	_, err := collectChunks(context.Background(), m, probeReq())
	me, ok := errors.AsType[*types.ModelError](err)
	if !ok {
		t.Fatalf("error = %v (%T), want a *types.ModelError", err, err)
	}
	if me.Class != types.ClassTransient {
		t.Errorf("Class = %v, want ClassTransient for a mid-stream read failure", me.Class)
	}
	if me.Provider != providerName {
		t.Errorf("Provider = %q, want %q", me.Provider, providerName)
	}
	if !errors.Is(err, readBoom) {
		t.Errorf("error %v does not carry the read failure", err)
	}
}

// cancelInDo cancels the call context inside RoundTrip and fails the
// send, so send observes the ended context instead of the transport
// failure.
type cancelInDo struct {
	cancel   func()
	requests int
}

func (t *cancelInDo) RoundTrip(r *http.Request) (*http.Response, error) {
	t.requests++
	t.cancel()
	return nil, errors.New("connection refused")
}

// cancelInRead cancels the call context inside RoundTrip and serves a
// body whose read fails, so the decoder sees the cancellation while
// reading a frame.
type cancelInRead struct {
	cancel   func()
	requests int
}

func (t *cancelInRead) RoundTrip(r *http.Request) (*http.Response, error) {
	t.requests++
	t.cancel()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(errBody{err: errors.New("read failed after cancellation")}),
		Request:    r,
	}, nil
}

// cancelInStatusRead cancels the call context inside RoundTrip and serves
// a non-2xx response whose body read fails, so the status classification
// sees the cancellation while reading the error frame.
type cancelInStatusRead struct {
	cancel   func()
	requests int
}

func (t *cancelInStatusRead) RoundTrip(r *http.Request) (*http.Response, error) {
	t.requests++
	t.cancel()
	return &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(errBody{err: errors.New("read failed after cancellation")}),
		Request:    r,
	}, nil
}

// cancelDuringErrorRead serves a non-2xx response and cancels the call
// context on the first error-body read, after the send already returned,
// so the classification itself runs while the caller's cancellation lands.
type cancelDuringErrorRead struct {
	cancel   func()
	requests int
}

type cancelOnReadBody struct{ cancel func() }

func (b cancelOnReadBody) Read([]byte) (int, error) {
	b.cancel()
	return 0, errors.New("read failed after cancellation")
}

func (t *cancelDuringErrorRead) RoundTrip(r *http.Request) (*http.Response, error) {
	t.requests++
	return &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(cancelOnReadBody{cancel: t.cancel}),
		Request:    r,
	}, nil
}

// servedStream answers every request with one complete 200 event stream,
// so the decoder reaches the terminal decision over a live transport.
type servedStream struct{ head []byte }

func (t *servedStream) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(bytes.NewReader(t.head)),
		Request:    r,
	}, nil
}

// cancelInKeys cancels the call context inside the credential lookup and
// fails it, so send observes the ended context instead of the lookup
// failure.
type cancelInKeys struct {
	cancel   func()
	requests int
}

func (t *cancelInKeys) ProviderKey(_ context.Context, _, _ string) (types.ProviderCredential, error) {
	t.requests++
	t.cancel()
	return types.ProviderCredential{}, errors.New("key lookup failed")
}

// cancelHanging holds the send until the call context ends, so only the
// supervisor's first-chunk clock can produce a verdict while the caller
// waits.
type cancelHanging struct{}

func (cancelHanging) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// cancelErr asserts err is the caller's own cancellation: the context
// error carrying want, never a classified model error.
func cancelErr(t *testing.T, err error, want error) {
	t.Helper()
	if err == nil {
		t.Fatal("err = nil, want the caller's context error")
	}
	if me, ok := errors.AsType[*types.ModelError](err); ok {
		t.Fatalf("err = a %v model error, want the caller's own context error", me.Class)
	}
	if !errors.Is(err, want) {
		t.Fatalf("err = %v, want it to carry %v", err, want)
	}
}

// TestCallerCancel witnesses the caller-cancellation contract: entry,
// send, key lookup, decode and the error-frame read surface
// context.Cause(ctx) untouched, and a provider first-chunk timeout stays
// a transient model error while the caller waits.
func TestCallerCancel(t *testing.T) {
	t.Run("model.caller-cancel-entry-and-cause", func(t *testing.T) {
		tr := &captureTransport{}
		m := newTestModel(t, tr, nil)

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := collectChunks(ctx, m, probeReq())
		cancelErr(t, err, context.Canceled)
		if tr.requests != 0 {
			t.Fatalf("sent %d requests after a pre-cancelled entry", tr.requests)
		}

		ctx, cancel = context.WithTimeout(context.Background(), -time.Second)
		defer cancel()
		_, err = collectChunks(ctx, m, probeReq())
		cancelErr(t, err, context.DeadlineExceeded)
		if tr.requests != 0 {
			t.Fatalf("sent %d requests after an expired deadline", tr.requests)
		}

		cause := errors.New("caller stopped waiting")
		causeCtx, cancelCause := context.WithCancelCause(context.Background())
		cancelCause(cause)
		_, err = collectChunks(causeCtx, m, probeReq())
		cancelErr(t, err, cause)
		if tr.requests != 0 {
			t.Fatalf("sent %d requests after a caused cancellation", tr.requests)
		}

		hung := newTestModel(t, &captureTransport{}, func(c *Config) {
			c.Client = &http.Client{Transport: cancelHanging{}}
			c.Profile.Timeout = types.ModelTimeout{FirstChunk: time.Millisecond, Idle: time.Hour}
		})
		stream := gohan.NewModelStream(hung)
		var timeoutErr error
		for _, e := range stream.Generate(context.Background(), probeReq()) {
			if e != nil {
				timeoutErr = e
				break
			}
		}
		me, ok := errors.AsType[*types.ModelError](timeoutErr)
		if !ok {
			t.Fatalf("error = %v (%T), want a *types.ModelError", timeoutErr, timeoutErr)
		}
		if me.Class != types.ClassTransient {
			t.Errorf("Class = %v, want ClassTransient for a first-chunk timeout", me.Class)
		}
		// The supervisor attributes the timeout to the endpoint profile,
		// not to the adapter.
		if me.Provider != "claude-test" {
			t.Errorf("Provider = %q, want the profile name", me.Provider)
		}
	})

	t.Run("model.caller-cancel-not-retryable", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			config func(cancel func()) (mutate func(*Config), reached func() int)
		}{
			{"cancel during send", func(cancel func()) (func(*Config), func() int) {
				tr := &cancelInDo{cancel: cancel}
				return func(c *Config) { c.Client = &http.Client{Transport: tr} },
					func() int { return tr.requests }
			}},
			{"cancel during read", func(cancel func()) (func(*Config), func() int) {
				tr := &cancelInRead{cancel: cancel}
				return func(c *Config) { c.Client = &http.Client{Transport: tr} },
					func() int { return tr.requests }
			}},
			{"cancel during error read", func(cancel func()) (func(*Config), func() int) {
				tr := &cancelInStatusRead{cancel: cancel}
				return func(c *Config) { c.Client = &http.Client{Transport: tr} },
					func() int { return tr.requests }
			}},
			{"cancel during key lookup", func(cancel func()) (func(*Config), func() int) {
				keys := &cancelInKeys{cancel: cancel}
				return func(c *Config) { c.KeySource = keys },
					func() int { return keys.requests }
			}},
		} {
			ctx, cancel := context.WithCancel(context.Background())
			mutate, reached := tc.config(cancel)
			m := newTestModel(t, &captureTransport{}, mutate)
			_, err := collectChunks(ctx, m, probeReq())
			cancel()
			cancelErr(t, err, context.Canceled)
			if n := reached(); n != 1 {
				t.Fatalf("%s: reached the cancelled phase %d times, want the call to pass entry and reach it once", tc.name, n)
			}
		}
	})

	t.Run("cancel during error read preserves the caller cause", func(t *testing.T) {
		cause := errors.New("caller stopped waiting")
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		tr := &cancelDuringErrorRead{cancel: func() { cancel(cause) }}
		m := newTestModel(t, &captureTransport{}, func(c *Config) { c.Client = &http.Client{Transport: tr} })
		_, err := collectChunks(ctx, m, probeReq())
		cancelErr(t, err, cause)
		if tr.requests != 1 {
			t.Fatalf("reached the endpoint %d times, want the classified call to happen once", tr.requests)
		}
	})

	t.Run("cancel during terminal batch emission", func(t *testing.T) {
		tr := &servedStream{head: sse(
			compMsgStart(),
			compToolStart(0, "toolu_1", "search"),
			compArgsDelta(0, `{"q":"go"}`),
			compBlockStop(0),
			compToolStart(1, "toolu_2", "store"),
			compArgsDelta(1, `{"v":2}`),
			compBlockStop(1),
			compMsgDelta("tool_use"),
			compStop(),
		)}
		m := newTestModel(t, &captureTransport{}, func(c *Config) {
			c.Client = &http.Client{Transport: tr}
		})

		cause := errors.New("caller stopped waiting")
		ctx, cancel := context.WithCancelCause(context.Background())
		defer cancel(nil)
		var term error
		var after []types.ModelChunk
		fired := false
		for chunk, err := range m.Generate(ctx, probeReq()) {
			if err != nil {
				term = err
				continue
			}
			if fired {
				after = append(after, chunk)
				continue
			}
			// A staged call carries its complete arguments; the per-frame
			// previews carry fragments without them, so the first staged
			// call lands inside the batch emission.
			if chunk.Kind == types.DeltaToolArgs && len(chunk.ToolUse.Args) > 0 {
				fired = true
				cancel(cause)
			}
		}
		if !fired {
			t.Fatal("no staged tool call was emitted, the test never reached the terminal batch")
		}
		cancelErr(t, term, cause)
		if len(after) > 0 {
			t.Fatalf("%d chunks followed the cancellation, want none: %+v", len(after), after)
		}
	})
}

// customDefaultTransport stands in for an application that replaced
// http.DefaultTransport with its own nonstandard round tripper.
type customDefaultTransport struct {
	requests int
}

func (t *customDefaultTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.requests++
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(bytes.NewReader(sse(compMsgStart(), compMsgDelta("end_turn"), compStop()))),
		Request:    r,
	}, nil
}

// TestServedClientDefaultTransport witnesses the default client's
// transport choice: an application-provided nonstandard
// http.DefaultTransport serves the calls instead of a panic. The global
// swap restores the saved value through t.Cleanup and runs sequentially,
// so no other test observes mutated state.
func TestServedClientDefaultTransport(t *testing.T) {
	prev := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = prev })
	custom := &customDefaultTransport{}
	http.DefaultTransport = custom

	m := newTestModel(t, &captureTransport{}, func(c *Config) { c.Client = nil })
	if m.hc.Transport != custom {
		t.Fatalf("default client transport = %T, want the application's own round tripper", m.hc.Transport)
	}
	if m.hc.CheckRedirect == nil {
		t.Error("default client lost the redirect refusal")
	}
	if m.hc.Timeout != 0 {
		t.Errorf("default client sets a whole-call timeout %v, want none", m.hc.Timeout)
	}

	chunks, err := collectChunks(context.Background(), m, probeReq())
	if err != nil {
		t.Fatalf("collectChunks: %v", err)
	}
	if custom.requests != 1 {
		t.Errorf("custom transport saw %d requests, want 1", custom.requests)
	}
	if len(chunks) == 0 {
		t.Error("stream produced no chunks over the custom transport")
	}
}
