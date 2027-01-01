package openai_test

import (
	"context"
	"errors"
	"io"
	"iter"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/openai"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/retry"
	"github.com/victorzhuk/gohan/std/route"
)

// wireProvider builds one provider over the proof profile; mod adjusts the
// config before construction so a test names only what differs from the
// default.
func wireProvider(t *testing.T, transport openai.Transport, mod func(*openai.Config)) *openai.Provider {
	t.Helper()
	cfg := openai.Config{
		Profile: types.ModelProfile{
			Name:    fixtureProfile,
			Version: fixtureVersion,
			Keys:    types.PlatformKey,
			Caps:    proofCaps(nil),
		},
		Keys:      simpleKeys(fixtureKeyID, fixtureToken),
		Transport: transport,
	}
	if mod != nil {
		mod(&cfg)
	}
	p, err := openai.New(cfg)
	if err != nil {
		t.Fatalf("build provider: %v", err)
	}
	return p
}

// cancelHoldingTransport records every send and holds the call open until
// the hold elapses or the request context ends, so a caller cancellation
// surfaces as a transport failure while the request is in flight.
type cancelHoldingTransport struct {
	sends atomic.Int32
	hold  time.Duration
}

func (t *cancelHoldingTransport) Do(r *http.Request) (*http.Response, error) {
	t.sends.Add(1)
	timer := time.NewTimer(t.hold)
	defer timer.Stop()
	select {
	case <-timer.C:
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader("data: [DONE]\n\n")),
			Request:    r,
		}, nil
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// cancelMidSendTransport cancels the caller's context inside Do and then
// fails like a wire that dropped mid-send, so the transport failure lands
// after the cancellation the caller owns, not as a context error itself.
type cancelMidSendTransport struct {
	sends  atomic.Int32
	cancel context.CancelFunc
}

func (t *cancelMidSendTransport) Do(r *http.Request) (*http.Response, error) {
	t.sends.Add(1)
	t.cancel()
	return nil, errors.New("connection reset by peer")
}

// cancelBlockingKeys fails the credential lookup only after the caller's
// context ended, so the failure is caused by the cancellation, not by auth.
type cancelBlockingKeys struct{}

func (k *cancelBlockingKeys) ProviderKey(ctx context.Context, profile, tenant string) (types.ProviderCredential, error) {
	<-ctx.Done()
	return types.ProviderCredential{}, errors.New("credential lookup failed")
}

// cancelThenUnauthorizedTransport cancels the caller's context and still
// answers 401, so a response that arrives after the cancellation must not
// be classified as an auth failure.
type cancelThenUnauthorizedTransport struct {
	sends  atomic.Int32
	cancel context.CancelFunc
}

func (t *cancelThenUnauthorizedTransport) Do(r *http.Request) (*http.Response, error) {
	t.sends.Add(1)
	t.cancel()
	return &http.Response{
		StatusCode: http.StatusUnauthorized,
		Status:     "401 Unauthorized",
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"invalid key","type":"invalid_request_error","code":"invalid_api_key"}}`)),
		Request:    r,
	}, nil
}

// cancelCountingModel is a second endpoint whose only job is to count the
// calls a defect would route to it.
type cancelCountingModel struct {
	profile types.ModelProfile
	calls   atomic.Int32
}

func (m *cancelCountingModel) Profile() types.ModelProfile { return m.profile }

func (m *cancelCountingModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls.Add(1)
	return func(yield func(types.ModelChunk, error) bool) {
		yield(types.ModelChunk{}, nil)
	}
}

func TestCallerCancel(t *testing.T) {
	t.Run("model.caller-cancel-entry-and-cause", func(t *testing.T) {
		const hold = 5 * time.Second

		// terminal drains one generator and demands exactly one error: a
		// cancellation that yields nothing, or one that keeps yielding,
		// must fail here.
		terminal := func(t *testing.T, seq iter.Seq2[types.ModelChunk, error]) error {
			t.Helper()
			var errs []error
			for _, err := range seq {
				if err != nil {
					errs = append(errs, err)
				}
			}
			if len(errs) != 1 {
				t.Fatalf("terminal errors = %d (%v), want exactly one", len(errs), errs)
			}
			var modelErr *types.ModelError
			if errors.As(errs[0], &modelErr) {
				t.Errorf("caller cancellation yielded a *ModelError: %v", errs[0])
			}
			return errs[0]
		}

		entryCause := errors.New("caller stopped the run")
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(entryCause)
		tp := &cancelHoldingTransport{hold: hold}
		p := wireProvider(t, tp, nil)
		if err := terminal(t, p.Generate(ctx, proofRequest("usage estimated"))); !errors.Is(err, entryCause) {
			t.Errorf("entry cancellation yielded %v, want the caller cause", err)
		}
		if got := tp.sends.Load(); got != 0 {
			t.Errorf("transport sent %d requests for a cancelled entry, want 0", got)
		}

		tp = &cancelHoldingTransport{hold: hold}
		p = wireProvider(t, tp, nil)
		deadlineCtx, stopDeadline := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer stopDeadline()
		if err := terminal(t, p.Generate(deadlineCtx, proofRequest("usage estimated"))); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("caller deadline yielded %v, want the deadline", err)
		}

		runCause := errors.New("run aborted by the caller")
		tp = &cancelHoldingTransport{hold: hold}
		p = wireProvider(t, tp, nil)
		causeCtx, stopCause := context.WithCancelCause(context.Background())
		time.AfterFunc(50*time.Millisecond, func() { stopCause(runCause) })
		defer func() { stopCause(nil) }()
		if err := terminal(t, p.Generate(causeCtx, proofRequest("usage estimated"))); !errors.Is(err, runCause) {
			t.Errorf("caller cause yielded %v, want the cause", err)
		}

		tp = &cancelHoldingTransport{hold: hold}
		p = wireProvider(t, tp, func(cfg *openai.Config) { cfg.Keys = &cancelBlockingKeys{} })
		keyDeadline, stopKeyDeadline := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer stopKeyDeadline()
		if err := terminal(t, p.Generate(keyDeadline, proofRequest("usage estimated"))); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("credential failure under a caller deadline yielded %v, want the deadline", err)
		}
		if got := tp.sends.Load(); got != 0 {
			t.Errorf("transport sent %d requests behind a failed credential lookup, want 0", got)
		}

		unauthorizedCtx, stopUnauthorized := context.WithCancel(context.Background())
		utp := &cancelThenUnauthorizedTransport{cancel: stopUnauthorized}
		defer stopUnauthorized()
		p = wireProvider(t, utp, nil)
		if err := terminal(t, p.Generate(unauthorizedCtx, proofRequest("usage estimated"))); !errors.Is(err, context.Canceled) {
			t.Errorf("unauthorized response after a caller cancellation yielded %v, want the cancellation", err)
		}

		tp = &cancelHoldingTransport{hold: hold}
		p = wireProvider(t, tp, func(cfg *openai.Config) {
			cfg.Profile.Timeout.FirstChunk = 30 * time.Millisecond
		})
		callerCtx, stopCaller := context.WithCancel(context.Background())
		defer stopCaller()
		stream := gohan.NewModelStream(p)
		var timeoutErrs []error
		for _, err := range stream.Generate(callerCtx, proofRequest("usage estimated")) {
			if err != nil {
				timeoutErrs = append(timeoutErrs, err)
			}
		}
		if len(timeoutErrs) != 1 {
			t.Fatalf("first-chunk timeout errors = %d (%v), want exactly one", len(timeoutErrs), timeoutErrs)
		}
		var modelErr *types.ModelError
		if !errors.As(timeoutErrs[0], &modelErr) {
			t.Fatalf("first-chunk timeout yielded %T (%v), want a *ModelError", timeoutErrs[0], timeoutErrs[0])
		}
		if modelErr.Class != types.ClassTransient {
			t.Errorf("timeout class %d, want transient", modelErr.Class)
		}
		if callerCtx.Err() != nil {
			t.Errorf("caller context ended (%v), want the caller still waiting", callerCtx.Err())
		}
	})

	t.Run("model.caller-cancel-not-retryable", func(t *testing.T) {
		ctx, stop := context.WithCancel(context.Background())
		tp := &cancelMidSendTransport{cancel: stop}
		defer stop()

		p := wireProvider(t, tp, nil)
		fb := &cancelCountingModel{profile: types.ModelProfile{Name: "fallback"}}

		breaker := route.NewBreaker(route.WithOpenThreshold(3), route.WithWindow(time.Hour))
		seed := &types.ModelError{Class: types.ClassTransient, Code: "seed"}
		breaker.Record(seed)
		breaker.Record(seed)
		if breaker.State() != route.Closed {
			t.Fatalf("seeded breaker state %v, want Closed under the threshold", breaker.State())
		}

		r, err := route.NewRouter([]types.Model{p, fb}, route.WithBreaker(fixtureProfile, breaker))
		if err != nil {
			t.Fatalf("build router: %v", err)
		}
		callRoute := route.Fallback(r, func(m types.Model) types.ModelFunc {
			return retry.Exponential(
				retry.WithMaxRetries(3),
				retry.WithBackoff(time.Millisecond),
				retry.WithMaxBackoff(time.Millisecond),
			)(m.Generate)
		})

		var terminal []error
		for _, streamErr := range callRoute(ctx, proofRequest("usage estimated")) {
			if streamErr != nil {
				terminal = append(terminal, streamErr)
			}
		}
		if len(terminal) != 1 {
			t.Fatalf("terminal errors = %d (%v), want exactly one", len(terminal), terminal)
		}
		err = terminal[0]
		var modelErr *types.ModelError
		if errors.As(err, &modelErr) {
			t.Errorf("cancelled send yielded a *ModelError: %v", err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled send yielded %v, want context.Canceled", err)
		}
		if got := tp.sends.Load(); got != 1 {
			t.Errorf("primary sends = %d, want the cancelled attempt only", got)
		}
		if got := fb.calls.Load(); got != 0 {
			t.Errorf("fallback calls = %d, want none after a caller cancellation", got)
		}
		if breaker.State() != route.Closed {
			t.Errorf("breaker state %v after the cancelled attempt, want Closed with the count held at two", breaker.State())
		}

		breaker.Record(&types.ModelError{Class: types.ClassTransient, Code: "third"})
		if breaker.State() != route.Open {
			t.Errorf("breaker state %v after the third failure, want Open", breaker.State())
		}
	})
}

type echoingTransport struct{ token string }

func (t echoingTransport) Do(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial failed with " + t.token)
}

type cancelAfterResponseTransport struct{ cancel context.CancelFunc }

func (t *cancelAfterResponseTransport) Do(r *http.Request) (*http.Response, error) {
	t.cancel()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader("data: [DONE]\n\n")),
		Request:    r,
	}, nil
}

func TestChatTransportWitnesses(t *testing.T) {
	t.Run("redacts-transport-error-credential", func(t *testing.T) {
		p := wireProvider(t, echoingTransport{token: fixtureToken}, nil)
		err := drainErr(p, proofRequest("usage estimated"))
		if err == nil {
			t.Fatal("transport failure was swallowed")
		}
		if strings.Contains(err.Error(), fixtureToken) {
			t.Fatalf("error %v carries the credential", err)
		}
		if me, ok := errors.AsType[*types.ModelError](err); !ok || me.Class != types.ClassTransient {
			t.Fatalf("error %v, want a transient model error", err)
		}
	})

	t.Run("rechecks-cancellation-after-response", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		p := wireProvider(t, &cancelAfterResponseTransport{cancel: cancel}, nil)
		var got error
		for _, err := range p.Generate(ctx, proofRequest("usage estimated")) {
			if err != nil {
				got = err
				break
			}
		}
		if !errors.Is(got, context.Canceled) {
			t.Fatalf("error %v, want context.Canceled", got)
		}
		if _, ok := errors.AsType[*types.ModelError](got); ok {
			t.Fatalf("error %T is a provider failure, want the bare cancellation", got)
		}
	})
}
