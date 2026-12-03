package anthropic

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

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

// cancelDuringSend cancels the call context inside RoundTrip, after the
// pre-send check passed, so the decoder observes a mid-flight
// cancellation on its first frame.
type cancelDuringSend struct {
	cancel func()
}

func (t *cancelDuringSend) RoundTrip(r *http.Request) (*http.Response, error) {
	t.cancel()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(bytes.NewReader(sse(compMsgStart()))),
		Request:    r,
	}, nil
}

func TestStreamCancelClassified(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := &cancelDuringSend{cancel: cancel}
	m := newTestModel(t, &captureTransport{}, func(c *Config) { c.Client = &http.Client{Transport: tr} })
	_, err := collectChunks(ctx, m, probeReq())
	me, ok := errors.AsType[*types.ModelError](err)
	if !ok {
		t.Fatalf("error = %v (%T), want a *types.ModelError", err, err)
	}
	if me.Class != types.ClassTransient {
		t.Errorf("Class = %v, want ClassTransient for a cancelled call", me.Class)
	}
	if me.Provider != providerName {
		t.Errorf("Provider = %q, want %q", me.Provider, providerName)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v does not carry context.Canceled", err)
	}
}

// deadTransport cancels the context and reports a transport failure, so
// send classifies the cancellation instead of surfacing a raw ctx error.
type deadTransport struct {
	cancel func()
}

func (t *deadTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	t.cancel()
	return nil, errors.New("connection refused")
}

func TestSendCancelClassified(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tr := &deadTransport{cancel: cancel}
	m := newTestModel(t, &captureTransport{}, func(c *Config) { c.Client = &http.Client{Transport: tr} })
	_, err := collectChunks(ctx, m, probeReq())
	me, ok := errors.AsType[*types.ModelError](err)
	if !ok {
		t.Fatalf("error = %v (%T), want a *types.ModelError", err, err)
	}
	if me.Class != types.ClassTransient {
		t.Errorf("Class = %v, want ClassTransient for a cancelled send", me.Class)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v does not carry context.Canceled", err)
	}
}

// TestGeneratePreCanceledClassified witnesses the pre-send guard: a call
// whose context is already cancelled before the first byte yields a
// transient model error carrying the provider and the cancellation cause,
// not a raw context error.
func TestGeneratePreCanceledClassified(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := newTestModel(t, &captureTransport{}, nil)
	_, err := collectChunks(ctx, m, probeReq())
	me, ok := errors.AsType[*types.ModelError](err)
	if !ok {
		t.Fatalf("error = %v (%T), want a *types.ModelError", err, err)
	}
	if me.Class != types.ClassTransient {
		t.Errorf("Class = %v, want ClassTransient for a pre-cancelled call", me.Class)
	}
	if me.Provider != providerName {
		t.Errorf("Provider = %q, want %q", me.Provider, providerName)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error %v does not carry context.Canceled", err)
	}
}
