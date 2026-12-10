package conformance

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// transcribeScenarioIDs are the scenario IDs the Transcribe suite owns, in
// run order.
var transcribeScenarioIDs = []string{
	"model.transcribe-error-classes",
}

// TranscribeScenarios runs shared transcriber behavior under registered
// scenario IDs. newTranscriber builds the transcriber under test for one
// scenario profile and fixture replay, together with a counter of the
// requests that reached the wire; the suite asserts exact counts on the
// rate-limit and drift paths, where the adapter must act without a second
// send.
func TranscribeScenarios(t *testing.T, newTranscriber func(types.ModelProfile, Fixture) (types.Transcriber, func() int), fixtures Fixtures) {
	t.Helper()
	runTranscribeScenarios(testingTB{t}, newTranscriber, fixtures)
}

func runTranscribeScenarios(tb conformanceTB, newTranscriber func(types.ModelProfile, Fixture) (types.Transcriber, func() int), fixtures Fixtures) {
	tb.Helper()

	// serveFixture is the recorded success the harness replays: its usage
	// names the model version the provider served, which the drift check
	// observes.
	var serveFixture Fixture
	for _, fx := range fixtures {
		if fx.Kind == FixtureUsage && fx.Usage != nil && fx.Usage.ModelVersion != "" {
			serveFixture = fx
			break
		}
	}

	audio := types.TranscribeRequest{Audio: types.Audio{MIME: "audio/wav", Data: []byte("conformance")}}

	tb.Run("model.transcribe-error-classes", func(tb conformanceTB) {
		profile := transcribeProfile(false)
		for _, fx := range fixtures {
			if fx.Kind != FixtureError {
				continue
			}
			tr, count := newTranscriber(profile, fx)
			_, err := tr.Transcribe(context.Background(), audio)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok {
				tb.Errorf("%s (status %d, code %q) was swallowed or mistyped, want *ModelError class %d", fx.Name, fx.Status, fx.Code, fx.Class)
				continue
			}
			if me.Class != fx.Class {
				tb.Errorf("class %d, want %d for %s", me.Class, fx.Class, fx.Name)
			}
			if fx.RetryAfter > 0 {
				if me.RetryAfter != fx.RetryAfter {
					tb.Errorf("RetryAfter %s, want %s for %s", me.RetryAfter, fx.RetryAfter, fx.Name)
				}
				if n := count(); n != 1 {
					tb.Errorf("%d wire requests for %s, want 1: a rate limited call is never retried", n, fx.Name)
				}
			}
		}
		if serveFixture.Usage == nil {
			return
		}
		tr, count := newTranscriber(transcribeProfile(true), serveFixture)
		_, err := tr.Transcribe(context.Background(), audio)
		me, ok := errors.AsType[*types.ModelError](err)
		if !ok {
			tb.Errorf("served model %q under a strict pinned profile without a *ModelError, want class %d", serveFixture.Usage.ModelVersion, types.ClassVersionDrift)
			return
		}
		if me.Class != types.ClassVersionDrift {
			tb.Errorf("class %d, want %d when the served model leaves the pinned version", me.Class, types.ClassVersionDrift)
		}
		if n := count(); n != 1 {
			tb.Errorf("%d wire requests for a drifting call, want 1: the adapter never retries", n)
		}
	})
}

// transcribeProfile builds the profile one scenario drives: the suite
// controls version strictness and the platform key mode, while the harness
// behind newTranscriber owns the key source itself. The pinned version
// names a transcription model the adapter under test declares, so a served
// model a fixture names always drifts from it.
func transcribeProfile(strict bool) types.ModelProfile {
	return types.ModelProfile{
		Name:    "transcribe-conformance",
		Version: "gpt-transcribe",
		Caps: types.Caps{
			StrictVersion: strict,
		},
		Keys: types.PlatformKey,
	}
}
