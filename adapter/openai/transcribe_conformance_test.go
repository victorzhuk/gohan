package openai_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/openai"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/conformance"
)

// transcribePlayback replays one fixture against the transcription wire.
// Error fixtures carry the recorded status, code and Retry-After; success
// fixtures answer a 12-second duration usage and name the served model the
// fixture recorded.
type transcribePlayback struct {
	fx       conformance.Fixture
	profile  types.ModelProfile
	requests int
}

func (p *transcribePlayback) Do(r *http.Request) (*http.Response, error) {
	p.requests++
	if p.fx.Kind == conformance.FixtureError {
		header := http.Header{}
		if p.fx.RetryAfter > 0 {
			header.Set("Retry-After", strconv.FormatInt(int64(p.fx.RetryAfter/time.Second), 10))
		}
		return transcribeReply(r, p.fx.Status, header, map[string]any{
			"error": map[string]any{"message": "fixture " + p.fx.Name, "code": p.fx.Code},
		}), nil
	}
	payload := map[string]any{
		"text":      "conformance text",
		"languages": []any{map[string]any{"code": "en"}},
		"usage":     map[string]any{"type": "duration", "seconds": 12},
	}
	if p.fx.Usage != nil {
		payload["model"] = p.fx.Usage.ModelVersion
	}
	return transcribeReply(r, http.StatusOK, http.Header{}, payload), nil
}

func transcribeReply(r *http.Request, status int, header http.Header, payload any) *http.Response {
	encoded, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(bytes.NewReader(encoded)),
		Request:    r,
	}
}

func newConformanceTranscriber(profile types.ModelProfile, fx conformance.Fixture) (types.Transcriber, func() int) {
	tp := &transcribePlayback{fx: fx, profile: profile}
	e, err := openai.NewTranscriber(openai.TranscribeConfig{
		Profile:   profile,
		Endpoint:  "https://transcribe.invalid/v1",
		Keys:      simpleKeys(fixtureKeyID, fixtureToken),
		Transport: tp,
	})
	if err != nil {
		panic(err)
	}
	return e, func() int { return tp.requests }
}

func TestTranscriberConformance(t *testing.T) {
	conformance.TranscribeScenarios(t, newConformanceTranscriber, conformance.DefaultFixtures())
}
