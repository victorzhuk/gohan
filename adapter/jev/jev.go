// Package jev adapts the Jev decision provider to the gohan decider port.
// A request carries the marshalled state and the JSON schema the answer's
// value must satisfy; an answer must carry a schema-valid value and a
// probability in [0, 1]. Every other outcome is an error and yields no
// decision.
//
// The provider call sits behind [Client]. No implementation ships with the
// module yet: the live transport stays closed until an official Jev API
// with a documented endpoint exists.
package jev

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"

	"github.com/victorzhuk/gohan/core/types"
)

// Construction, transport and answer failures. Every returned error wraps
// one of these, so a caller can tell a wire problem from a bad answer and
// fail closed either way.
var (
	ErrNoClient      = errors.New("jev: no client configured")
	ErrNoStep        = errors.New("jev: step is empty")
	ErrSchema        = errors.New("jev: cannot derive output schema")
	ErrState         = errors.New("jev: cannot marshal state")
	ErrTransport     = errors.New("jev: transport failure")
	ErrInvalidAnswer = errors.New("jev: invalid answer")
)

const (
	spanDecide  = "gohan.decide"
	deciderName = "jev"
	attrDecider = "gohan.decider"
	attrStep    = "gohan.decider.step"

	// maxAnswerBytes caps one provider answer body, matching the tool
	// argument envelope ceiling.
	maxAnswerBytes = 1 << 20
)

// Request is the wire envelope the provider receives: the marshalled state
// and the JSON schema the answer's value must satisfy.
type Request struct {
	State  json.RawMessage `json:"state"`
	Schema json.RawMessage `json:"schema"`
}

// Client is the provider seam. An implementation performs one request and
// returns the HTTP status and response body. A transport failure returns an
// error instead.
type Client interface {
	Decide(ctx context.Context, req Request) (status int, body []byte, err error)
}

// Option configures a decider at construction.
type Option func(*config)

type config struct {
	client Client
	step   string
}

// WithClient wires the provider seam.
func WithClient(c Client) Option {
	return func(cfg *config) { cfg.client = c }
}

// WithStep names the step that consults the decider; it is recorded on the
// gohan.decide span.
func WithStep(step string) Option {
	return func(cfg *config) { cfg.step = step }
}

// decider is immutable after construction, so Decide is safe for
// concurrent use. err holds a construction failure reported from every
// call without consulting the client.
type decider[S, D any] struct {
	client Client
	step   string
	schema json.RawMessage
	parsed map[string]any
	err    error
}

// New returns a Jev decider for the state type S and the answer type D.
// A missing client, an empty step or an answer type whose schema cannot be
// derived do not fail the call: the decider stores the reason and reports
// it from every Decide.
func New[S, D any](opts ...Option) types.Decider[S, D] {
	var cfg config
	for _, opt := range opts {
		opt(&cfg)
	}
	d := &decider[S, D]{client: cfg.client, step: cfg.step}
	if cfg.client == nil {
		d.err = fmt.Errorf("jev: %w", ErrNoClient)
		return d
	}
	if cfg.step == "" {
		d.err = fmt.Errorf("jev: %w", ErrNoStep)
		return d
	}
	schema, err := types.NewSchemaBuilder().Schema(reflect.TypeFor[D]())
	if err != nil {
		d.err = fmt.Errorf("jev: %w: %w", ErrSchema, err)
		return d
	}
	var parsed map[string]any
	dec := json.NewDecoder(bytes.NewReader(schema))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		d.err = fmt.Errorf("jev: %w: %w", ErrSchema, err)
		return d
	}
	if err := validateSchema(parsed, "value"); err != nil {
		d.err = fmt.Errorf("jev: %w: %w", ErrSchema, err)
		return d
	}
	d.schema, d.parsed = schema, parsed
	return d
}

// Decide marshals the state, consults the provider once and maps a valid
// answer onto the decision with the answer's probability as the confidence.
// Any other outcome returns an error and leaves the decision at its zero
// value.
func (d *decider[S, D]) Decide(ctx context.Context, state S) (types.Decision[D], error) {
	var zero types.Decision[D]
	if d.err != nil {
		return zero, d.err
	}
	stateJSON, err := json.Marshal(state)
	if err != nil {
		return zero, fmt.Errorf("jev: marshal state: %w", ErrState)
	}
	sctx := ctx
	end := func(...types.Attr) {}
	if tel := types.TelemetryFrom(ctx); tel != nil {
		sctx, end = tel.StartSpan(ctx, spanDecide)
	}
	return d.consult(sctx, end, stateJSON)
}

func (d *decider[S, D]) consult(ctx context.Context, end func(...types.Attr), stateJSON []byte) (types.Decision[D], error) {
	var zero types.Decision[D]
	fail := func(err error) (types.Decision[D], error) {
		end(
			types.String(attrDecider, deciderName),
			types.String(attrStep, d.step),
			types.String(types.KeyRouterDecision, "error"),
		)
		return zero, err
	}
	status, body, err := d.client.Decide(ctx, Request{State: stateJSON, Schema: d.schema})
	if err != nil {
		return fail(fmt.Errorf("jev: %w: %w", ErrTransport, err))
	}
	if status < 200 || status > 299 {
		return fail(fmt.Errorf("jev: %w: status %d", ErrTransport, status))
	}
	raw, probability, err := decodeAnswer(body)
	if err != nil {
		return fail(err)
	}
	decoded, err := decodeJSONValue(raw)
	if err != nil {
		return fail(err)
	}
	if err := schemaMatch(d.parsed, decoded, "value"); err != nil {
		return fail(fmt.Errorf("jev: %w: %v", ErrInvalidAnswer, err))
	}
	var out D
	if err := json.Unmarshal(raw, &out); err != nil {
		return fail(fmt.Errorf("jev: %w: decode value: %v", ErrInvalidAnswer, err))
	}
	if probability == nil {
		return fail(fmt.Errorf("jev: %w: missing probability", ErrInvalidAnswer))
	}
	confidence := *probability
	if math.IsNaN(confidence) || math.IsInf(confidence, 0) || confidence < 0 || confidence > 1 {
		return fail(fmt.Errorf("jev: %w: probability %v outside [0, 1]", ErrInvalidAnswer, confidence))
	}
	end(
		types.String(attrDecider, deciderName),
		types.String(attrStep, d.step),
		types.Float(types.KeyRouterConfidence, confidence),
	)
	return types.Decision[D]{Value: out, Confidence: confidence}, nil
}

// decodeAnswer splits the body into the raw value and the probability.
// UseNumber keeps numeric tokens exact for the value check; the probability
// decodes into a float so NaN, infinities and range stay detectable. The
// body must hold exactly one bounded JSON document.
func decodeAnswer(body []byte) (json.RawMessage, *float64, error) {
	if len(body) > maxAnswerBytes {
		return nil, nil, fmt.Errorf("jev: %w: body exceeds %d bytes", ErrInvalidAnswer, maxAnswerBytes)
	}
	var wire struct {
		Value       json.RawMessage `json:"value"`
		Probability *float64        `json:"probability"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if err := dec.Decode(&wire); err != nil {
		return nil, nil, fmt.Errorf("jev: %w: malformed body: %v", ErrInvalidAnswer, err)
	}
	if err := requireEOF(dec); err != nil {
		return nil, nil, err
	}
	if len(wire.Value) == 0 {
		return nil, nil, fmt.Errorf("jev: %w: missing value", ErrInvalidAnswer)
	}
	return wire.Value, wire.Probability, nil
}

func decodeJSONValue(raw json.RawMessage) (any, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("jev: %w: value is not valid JSON: %v", ErrInvalidAnswer, err)
	}
	if err := requireEOF(dec); err != nil {
		return nil, err
	}
	return v, nil
}

// requireEOF rejects any token after the decoded document.
func requireEOF(dec *json.Decoder) error {
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return fmt.Errorf("jev: %w: trailing data after document", ErrInvalidAnswer)
		}
		return fmt.Errorf("jev: %w: trailing data after document: %v", ErrInvalidAnswer, err)
	}
	return nil
}
