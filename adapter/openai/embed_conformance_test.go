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

// embedPlayback replays one fixture against the embeddings wire. Error
// fixtures carry the recorded status, code and Retry-After; success
// fixtures answer with one single-value vector per input, served in reverse
// data order, and a usage block only when the fixture recorded one.
type embedPlayback struct {
	fx       conformance.Fixture
	profile  types.ModelProfile
	requests int
}

func (p *embedPlayback) Do(r *http.Request) (*http.Response, error) {
	p.requests++
	if p.fx.Kind == conformance.FixtureError {
		header := http.Header{}
		if p.fx.RetryAfter > 0 {
			header.Set("Retry-After", strconv.FormatInt(int64(p.fx.RetryAfter/time.Second), 10))
		}
		return embedReply(r, p.fx.Status, header, map[string]any{
			"error": map[string]any{"message": "fixture " + p.fx.Name, "code": p.fx.Code},
		}), nil
	}
	var req struct {
		Input      []string `json:"input"`
		Dimensions int      `json:"dimensions"`
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, err
	}
	data := make([]map[string]any, len(req.Input))
	for i := range req.Input {
		data[i] = map[string]any{"index": i, "embedding": []float32{float32(i + 1)}}
	}
	slicesReverse(data)
	model := p.profile.Version
	payload := map[string]any{"model": model, "data": data}
	if p.fx.Usage != nil {
		payload["model"] = p.fx.Usage.ModelVersion
		payload["usage"] = map[string]any{"prompt_tokens": p.fx.Usage.InputTokens}
	}
	return embedReply(r, http.StatusOK, http.Header{}, payload), nil
}

func slicesReverse(data []map[string]any) {
	for i, j := 0, len(data)-1; i < j; i, j = i+1, j-1 {
		data[i], data[j] = data[j], data[i]
	}
}

func embedReply(r *http.Request, status int, header http.Header, payload any) *http.Response {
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

func newConformanceEmbedder(profile types.ModelProfile, fx conformance.Fixture) (types.Embedder, func() int) {
	tp := &embedPlayback{fx: fx, profile: profile}
	e, err := openai.NewEmbedder(openai.EmbedConfig{
		Profile:   profile,
		Endpoint:  "https://embed.invalid/v1",
		Keys:      simpleKeys(fixtureKeyID, fixtureToken),
		Transport: tp,
	})
	if err != nil {
		panic(err)
	}
	return e, func() int { return tp.requests }
}

func TestEmbedderConformance(t *testing.T) {
	conformance.EmbedScenarios(t, newConformanceEmbedder, conformance.DefaultFixtures())
}
