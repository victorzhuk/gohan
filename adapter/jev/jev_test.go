package jev

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

type inquiry struct {
	Message string `json:"message"`
	Tenant  string `json:"tenant"`
}

type triage struct {
	Category string `json:"category" enum:"billing,bug,feature"`
	Priority string `json:"priority"`
	Escalate bool   `json:"escalate"`
}

func TestJevDecider(t *testing.T) {
	t.Run("decider.jev-schema-validated", func(t *testing.T) {
		wantEnvelope := semanticJSON(t, fixture(t, "request.json"))
		client := &cassetteClient{cass: cassette{name: "response_ok.json", status: 200}}
		tel := &testTelemetry{}
		dec := New[inquiry, triage](WithClient(client), WithStep("triage"))
		ctx := types.WithTelemetry(t.Context(), tel)

		got, err := dec.Decide(ctx, inquiry{Message: "printer is on fire", Tenant: "acme"})
		if err != nil {
			t.Fatalf("decide: %v", err)
		}
		want := triage{Category: "billing", Priority: "high", Escalate: true}
		if got.Value != want {
			t.Errorf("value = %+v, want %+v", got.Value, want)
		}
		if got.Confidence != 0.92 {
			t.Errorf("confidence = %v, want 0.92", got.Confidence)
		}

		req := client.request()
		if !reflect.DeepEqual(semanticJSON(t, req.State), wantEnvelope["state"]) {
			t.Errorf("state mismatch: got %s", req.State)
		}
		if !reflect.DeepEqual(semanticJSON(t, req.Schema), wantEnvelope["schema"]) {
			t.Errorf("schema mismatch: got %s", req.Schema)
		}

		spans := tel.decideSpans()
		if len(spans) != 1 {
			t.Fatalf("gohan.decide spans = %d, want 1", len(spans))
		}
		assertAttr(t, spans[0], attrDecider, "jev")
		assertAttr(t, spans[0], attrStep, "triage")
		assertAttr(t, spans[0], types.KeyRouterConfidence, 0.92)

		t.Run("concurrent-decides", func(t *testing.T) {
			const workers = 8
			shared := &cassetteClient{cass: cassette{name: "response_ok.json", status: 200}}
			sharedTel := &testTelemetry{}
			sharedDec := New[inquiry, triage](WithClient(shared), WithStep("triage"))
			sharedCtx := types.WithTelemetry(t.Context(), sharedTel)
			var wg sync.WaitGroup
			errs := make([]error, workers)
			for i := range workers {
				wg.Add(1)
				go func() {
					defer wg.Done()
					_, errs[i] = sharedDec.Decide(sharedCtx, inquiry{Message: "printer is on fire", Tenant: "acme"})
				}()
			}
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Errorf("worker %d: %v", i, err)
				}
			}
			if calls := shared.calls(); calls != workers {
				t.Errorf("client calls = %d, want %d", calls, workers)
			}
			if spans := sharedTel.decideSpans(); len(spans) != workers {
				t.Errorf("gohan.decide spans = %d, want %d", len(spans), workers)
			}
		})
	})

	t.Run("decider.jev-failure-closed", func(t *testing.T) {
		cases := []struct {
			name    string
			cass    cassette
			wantErr error
		}{
			{"transport-error", cassette{name: "response_ok.json", status: 200, err: errors.New("connection refused")}, ErrTransport},
			{"non-2xx-status", cassette{name: "response_ok.json", status: 503}, ErrTransport},
			{"malformed-body", cassette{name: "response_malformed.json", status: 200}, ErrInvalidAnswer},
			{"schema-mismatch", cassette{name: "response_schema_mismatch.json", status: 200}, ErrInvalidAnswer},
			{"unknown-member", cassette{name: "response_unknown_member.json", status: 200}, ErrInvalidAnswer},
			{"missing-value", cassette{name: "response_missing_value.json", status: 200}, ErrInvalidAnswer},
			{"missing-probability", cassette{name: "response_missing_probability.json", status: 200}, ErrInvalidAnswer},
			{"non-numeric-probability", cassette{name: "response_non_numeric_probability.json", status: 200}, ErrInvalidAnswer},
			{"probability-above-one", cassette{name: "response_probability_above_one.json", status: 200}, ErrInvalidAnswer},
			{"probability-below-zero", cassette{name: "response_probability_below_zero.json", status: 200}, ErrInvalidAnswer},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tel := &testTelemetry{}
				dec := New[inquiry, triage](WithClient(&cassetteClient{cass: tc.cass}), WithStep("triage"))
				ctx := types.WithTelemetry(t.Context(), tel)

				got, err := dec.Decide(ctx, inquiry{Message: "printer is on fire", Tenant: "acme"})
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if got != (types.Decision[triage]{}) {
					t.Errorf("decision = %+v, want zero", got)
				}
				assertNoConfidenceAttr(t, tel)
			})
		}

		t.Run("state-marshal-failure", func(t *testing.T) {
			type sealed struct {
				Ch chan struct{}
			}
			tel := &testTelemetry{}
			dec := New[sealed, triage](WithClient(&cassetteClient{cass: cassette{name: "response_ok.json", status: 200}}), WithStep("triage"))
			ctx := types.WithTelemetry(t.Context(), tel)

			got, err := dec.Decide(ctx, sealed{Ch: make(chan struct{})})
			if !errors.Is(err, ErrState) {
				t.Fatalf("err = %v, want %v", err, ErrState)
			}
			if got != (types.Decision[triage]{}) {
				t.Errorf("decision = %+v, want zero", got)
			}
			assertNoConfidenceAttr(t, tel)
		})

		t.Run("construction-no-client", func(t *testing.T) {
			tel := &testTelemetry{}
			dec := New[inquiry, triage](WithStep("triage"))
			ctx := types.WithTelemetry(t.Context(), tel)

			got, err := dec.Decide(ctx, inquiry{Message: "printer is on fire", Tenant: "acme"})
			if !errors.Is(err, ErrNoClient) {
				t.Fatalf("err = %v, want %v", err, ErrNoClient)
			}
			if got != (types.Decision[triage]{}) {
				t.Errorf("decision = %+v, want zero", got)
			}
			if spans := tel.decideSpans(); len(spans) != 0 {
				t.Errorf("gohan.decide spans = %d, want 0", len(spans))
			}
		})

		t.Run("construction-empty-step", func(t *testing.T) {
			dec := New[inquiry, triage](WithClient(&cassetteClient{cass: cassette{name: "response_ok.json", status: 200}}))
			got, err := dec.Decide(t.Context(), inquiry{Message: "printer is on fire", Tenant: "acme"})
			if !errors.Is(err, ErrNoStep) {
				t.Fatalf("err = %v, want %v", err, ErrNoStep)
			}
			if got != (types.Decision[triage]{}) {
				t.Errorf("decision = %+v, want zero", got)
			}
		})

		t.Run("construction-schema-unsupported", func(t *testing.T) {
			dec := New[inquiry, int](WithClient(&cassetteClient{cass: cassette{name: "response_ok.json", status: 200}}), WithStep("triage"))
			got, err := dec.Decide(t.Context(), inquiry{Message: "printer is on fire", Tenant: "acme"})
			if !errors.Is(err, ErrSchema) {
				t.Fatalf("err = %v, want %v", err, ErrSchema)
			}
			if got != (types.Decision[int]{}) {
				t.Errorf("decision = %+v, want zero", got)
			}
		})
	})
}

type cassette struct {
	name   string
	status int
	err    error
}

type cassetteClient struct {
	mu     sync.Mutex
	cass   cassette
	got    Request
	called int
}

func (c *cassetteClient) Decide(_ context.Context, req Request) (int, []byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.called++
	c.got = req
	if c.cass.err != nil {
		return 0, nil, c.cass.err
	}
	body, err := os.ReadFile(filepath.Join("testdata", c.cass.name))
	if err != nil {
		return 0, nil, err
	}
	return c.cass.status, body, nil
}

func (c *cassetteClient) request() Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got
}

func (c *cassetteClient) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.called
}

type spanRecord struct {
	name  string
	attrs []types.Attr
}

type testTelemetry struct {
	mu    sync.Mutex
	spans []spanRecord
}

func (t *testTelemetry) StartSpan(ctx context.Context, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	t.mu.Lock()
	t.spans = append(t.spans, spanRecord{name: name, attrs: append([]types.Attr(nil), attrs...)})
	idx := len(t.spans) - 1
	t.mu.Unlock()
	return ctx, func(extra ...types.Attr) {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.spans[idx].attrs = append(t.spans[idx].attrs, extra...)
	}
}

func (t *testTelemetry) Count(_ context.Context, _ string, _ int64, _ ...types.Attr) {}

func (t *testTelemetry) Record(_ context.Context, _ string, _ float64, _ ...types.Attr) {}

func (t *testTelemetry) decideSpans() []spanRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	var spans []spanRecord
	for _, s := range t.spans {
		if s.name == spanDecide {
			spans = append(spans, s)
		}
	}
	return spans
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func semanticJSON(t *testing.T, b []byte) map[string]any {
	t.Helper()
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	return v
}

func assertAttr(t *testing.T, span spanRecord, key string, want any) {
	t.Helper()
	for _, a := range span.attrs {
		if a.Key == key {
			if a.Value != want {
				t.Errorf("attr %s = %v, want %v", key, a.Value, want)
			}
			return
		}
	}
	t.Errorf("attr %s missing on span %s", key, span.name)
}

func assertNoConfidenceAttr(t *testing.T, tel *testTelemetry) {
	t.Helper()
	tel.mu.Lock()
	defer tel.mu.Unlock()
	for _, s := range tel.spans {
		for _, a := range s.attrs {
			if a.Key == types.KeyRouterConfidence {
				t.Errorf("span %s emitted confidence attr on a failure path", s.name)
			}
		}
	}
}
