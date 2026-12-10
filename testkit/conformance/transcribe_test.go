package conformance

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// TestTranscribeConformance proves the transcribe suite accepts a conforming
// double without putting a scenario ID on a real *testing.T: the runner
// drives a capture double, and the run must cover exactly the owned
// scenario IDs with no failure.
func TestTranscribeConformance(t *testing.T) {
	capture := newTranscribeCapture()
	runTranscribeScenarios(capture, conformingTranscribeFor, DefaultFixtures())
	for id, failed := range capture.failures {
		t.Errorf("scenario %s failed against a conforming double: %v", id, failed)
	}
	got := slices.Sorted(maps.Keys(capture.visited))
	want := slices.Sorted(slices.Values(transcribeScenarioIDs))
	if !slices.Equal(got, want) {
		t.Errorf("suite ran %v, want exactly %v", got, want)
	}
}

// TestTranscribeConformanceRejects proves each transcribe assertion has
// teeth: a double that violates exactly one behaviour fails only the
// scenario that owns it, so a green run means the assertions fired.
func TestTranscribeConformanceRejects(t *testing.T) {
	tests := []struct {
		name    string
		factory func(types.ModelProfile, Fixture) (types.Transcriber, func() int)
		want    string
	}{
		{"wrong class mapping", transcribeWrongClassFor, "model.transcribe-error-classes"},
		{"dropped retry after", transcribeDropsRetryAfterFor, "model.transcribe-error-classes"},
		{"retried rate limit", transcribeRetriesFor, "model.transcribe-error-classes"},
		{"served drift", transcribeServesDriftFor, "model.transcribe-error-classes"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capture := newTranscribeCapture()
			runTranscribeScenarios(capture, tt.factory, DefaultFixtures())
			if !capture.failures[tt.want] {
				t.Errorf("intended scenario %s passed on a non-conforming double; failures were %v", tt.want, sortedKeys(capture.failures))
			}
			for id := range capture.failures {
				if id != tt.want {
					t.Errorf("scenario %s also failed; the double must violate only %s", id, tt.want)
				}
			}
		})
	}
}

// transcribeCapture runs the suite without a real *testing.T and attributes
// every failure to the scenario that raised it.
type transcribeCapture struct {
	current  string
	visited  map[string]bool
	failures map[string]bool
}

func newTranscribeCapture() *transcribeCapture {
	return &transcribeCapture{visited: map[string]bool{}, failures: map[string]bool{}}
}

func (c *transcribeCapture) Helper() {}

func (c *transcribeCapture) Fatalf(f string, a ...any) { c.failures[c.current] = true }

func (c *transcribeCapture) Errorf(f string, a ...any) { c.failures[c.current] = true }

func (c *transcribeCapture) Failed() bool { return len(c.failures) > 0 }

func (c *transcribeCapture) Run(name string, fn func(tb conformanceTB)) bool {
	prev := c.current
	c.current = name
	c.visited[name] = true
	fn(c)
	c.current = prev
	return !c.failures[name]
}

// conformingTranscriber is the positive control: a double that honours every
// transcribe claim the suite asserts, replaying its fixture the way an
// adapter harness does. Every fixture answers after exactly one wire call.
type conformingTranscriber struct {
	profile types.ModelProfile
	fx      Fixture
	wire    int
}

func newConformingTranscriber(profile types.ModelProfile, fx Fixture) (*conformingTranscriber, func() int) {
	e := &conformingTranscriber{profile: profile, fx: fx}
	return e, func() int { return e.wire }
}

func conformingTranscribeFor(profile types.ModelProfile, fx Fixture) (types.Transcriber, func() int) {
	return newConformingTranscriber(profile, fx)
}

func (e *conformingTranscriber) Profile() types.ModelProfile { return e.profile }

func (e *conformingTranscriber) Transcribe(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error) {
	return e.serve(ctx, req)
}

func (e *conformingTranscriber) serve(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error) {
	e.wire++
	served := ""
	if e.fx.Usage != nil {
		served = e.fx.Usage.ModelVersion
	}
	if e.profile.Caps.StrictVersion && (served == "" || served != e.profile.Version) {
		return types.Transcript{}, &types.ModelError{
			Class:    types.ClassVersionDrift,
			Provider: e.profile.Name,
			Err:      fmt.Errorf("transcribe: served model %q leaves pinned version %q", served, e.profile.Version),
		}
	}
	if e.fx.Kind == FixtureError {
		return types.Transcript{}, &types.ModelError{
			Class:      e.fx.Class,
			Provider:   e.profile.Name,
			Status:     e.fx.Status,
			Code:       e.fx.Code,
			RetryAfter: e.fx.RetryAfter,
			Err:        fmt.Errorf("transcribe: provider sent status %d", e.fx.Status),
		}
	}
	return types.Transcript{
		Text:     "conformance text",
		Duration: 12 * time.Second,
		Usage:    types.SpeechUsage{AudioSeconds: 12, KeyID: "k-1", ModelVersion: served},
	}, nil
}

// transcribeWrongClassFor maps every provider failure onto the auth class.
func transcribeWrongClassFor(profile types.ModelProfile, fx Fixture) (types.Transcriber, func() int) {
	e, count := newConformingTranscriber(profile, fx)
	return wrongClassTranscriber{e}, count
}

type wrongClassTranscriber struct{ *conformingTranscriber }

func (e wrongClassTranscriber) Transcribe(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error) {
	tr, err := e.conformingTranscriber.Transcribe(ctx, req)
	if me, ok := errors.AsType[*types.ModelError](err); ok {
		me.Class = types.ClassAuth
	}
	return tr, err
}

// transcribeDropsRetryAfterFor strips RetryAfter from every ModelError.
func transcribeDropsRetryAfterFor(profile types.ModelProfile, fx Fixture) (types.Transcriber, func() int) {
	e, count := newConformingTranscriber(profile, fx)
	return dropsRetryAfterTranscriber{e}, count
}

type dropsRetryAfterTranscriber struct{ *conformingTranscriber }

func (e dropsRetryAfterTranscriber) Transcribe(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error) {
	tr, err := e.conformingTranscriber.Transcribe(ctx, req)
	if me, ok := errors.AsType[*types.ModelError](err); ok {
		me.RetryAfter = 0
	}
	return tr, err
}

// transcribeRetriesFor sends every rate-limited call twice: the counter
// must catch the second send.
func transcribeRetriesFor(profile types.ModelProfile, fx Fixture) (types.Transcriber, func() int) {
	e, count := newConformingTranscriber(profile, fx)
	return retriedTranscriber{e}, count
}

type retriedTranscriber struct{ *conformingTranscriber }

func (e retriedTranscriber) Transcribe(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error) {
	tr, err := e.conformingTranscriber.Transcribe(ctx, req)
	if me, ok := errors.AsType[*types.ModelError](err); ok && me.Class == types.ClassRateLimited {
		_, _ = e.conformingTranscriber.Transcribe(ctx, req)
	}
	return tr, err
}

// transcribeServesDriftFor drops version strictness, so a served model
// leaves the pinned version unnoticed.
func transcribeServesDriftFor(profile types.ModelProfile, fx Fixture) (types.Transcriber, func() int) {
	profile.Caps.StrictVersion = false
	return newConformingTranscriber(profile, fx)
}
