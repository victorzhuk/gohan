package conformance

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// TestEmbedConformance proves the embed suite accepts a conforming double
// without putting a scenario ID on a real *testing.T: the runner drives a
// capture double, and the run must cover exactly the owned scenario IDs
// with no failure.
func TestEmbedConformance(t *testing.T) {
	capture := newEmbedCapture()
	runEmbedScenarios(capture, conformingFor, DefaultFixtures())
	for id, failed := range capture.failures {
		t.Errorf("scenario %s failed against a conforming double: %v", id, failed)
	}
	got := slices.Sorted(maps.Keys(capture.visited))
	want := slices.Sorted(slices.Values(embedScenarioIDs))
	if !slices.Equal(got, want) {
		t.Errorf("suite ran %v, want exactly %v", got, want)
	}
}

// TestEmbedConformanceRejects proves each embed assertion has teeth: a
// double that violates exactly one behaviour fails only the scenario that
// owns it, so a green run means the assertions fired.
func TestEmbedConformanceRejects(t *testing.T) {
	tests := []struct {
		name    string
		factory func(types.ModelProfile, Fixture) (types.Embedder, func() int)
		want    string
	}{
		{"wrong class mapping", embedWrongClassFor, "model.embed-error-classes"},
		{"dropped retry after", embedDropsRetryAfterFor, "model.embed-retry-after"},
		{"reversed vector order", reversedOrderFor, "model.embed-order-preserved"},
		{"alias provenance", aliasStampFor, "model.embed-provenance"},
		{"served empty input", servesEmptyFor, "model.embed-empty-refused"},
		{"misclassified refusal", misclassifiedRefusalFor, "model.embed-empty-refused"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			capture := newEmbedCapture()
			runEmbedScenarios(capture, tt.factory, DefaultFixtures())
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

func sortedKeys(m map[string]bool) []string {
	return slices.Sorted(maps.Keys(m))
}

// embedCapture runs the suite without a real *testing.T and attributes
// every failure to the scenario that raised it.
type embedCapture struct {
	current  string
	visited  map[string]bool
	failures map[string]bool
}

func newEmbedCapture() *embedCapture {
	return &embedCapture{visited: map[string]bool{}, failures: map[string]bool{}}
}

func (c *embedCapture) Helper() {}

func (c *embedCapture) Fatalf(f string, a ...any) { c.failures[c.current] = true }

func (c *embedCapture) Errorf(f string, a ...any) { c.failures[c.current] = true }

func (c *embedCapture) Failed() bool { return len(c.failures) > 0 }

func (c *embedCapture) Run(name string, fn func(tb conformanceTB)) bool {
	prev := c.current
	c.current = name
	c.visited[name] = true
	fn(c)
	c.current = prev
	return !c.failures[name]
}

// conformingEmbedder is the positive control: a double that honours every
// embed claim the suite asserts, replaying its fixture the way an adapter
// harness does. The wire data arrives in reverse index order and the
// double must reorder it; refusals happen before the wire counter moves.
type conformingEmbedder struct {
	profile types.ModelProfile
	fx      Fixture
	wire    int
}

func newConforming(profile types.ModelProfile, fx Fixture) (*conformingEmbedder, func() int) {
	e := &conformingEmbedder{profile: profile, fx: fx}
	return e, func() int { return e.wire }
}

func conformingFor(profile types.ModelProfile, fx Fixture) (types.Embedder, func() int) {
	return newConforming(profile, fx)
}

func (e *conformingEmbedder) Profile() types.ModelProfile { return e.profile }

func (e *conformingEmbedder) Embed(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	if err := refuseEmbedRequest(e.profile, req); err != nil {
		return types.EmbedResponse{}, err
	}
	return e.serve(ctx, req)
}

func (e *conformingEmbedder) serve(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	e.wire++
	served := ""
	if e.fx.Usage != nil {
		served = e.fx.Usage.ModelVersion
	}
	if e.profile.Caps.StrictVersion && served != "" && served != e.profile.Version {
		return types.EmbedResponse{}, &types.ModelError{
			Class:    types.ClassVersionDrift,
			Provider: e.profile.Name,
			Err:      fmt.Errorf("embed: served model %q leaves pinned version %q", served, e.profile.Version),
		}
	}
	if e.fx.Kind == FixtureError {
		return types.EmbedResponse{}, &types.ModelError{
			Class:      e.fx.Class,
			Provider:   e.profile.Name,
			Status:     e.fx.Status,
			Code:       e.fx.Code,
			RetryAfter: e.fx.RetryAfter,
			Err:        fmt.Errorf("embed: provider sent status %d", e.fx.Status),
		}
	}
	return e.success(req, served), nil
}

// success answers one vector per input, value i+1 at position i, with the
// data array in reverse index order the way a provider sends it.
func (e *conformingEmbedder) success(req types.EmbedRequest, served string) types.EmbedResponse {
	n := len(req.Texts)
	out := types.EmbedResponse{Vectors: make([]types.Embedding, n)}
	if e.fx.Usage != nil {
		out.Usage = types.EmbedUsage{
			InputTokens:  e.fx.Usage.InputTokens,
			KeyID:        "k-1",
			ModelVersion: served,
		}
	}
	for p := range n {
		i := n - 1 - p
		out.Vectors[n-1-p] = types.Embedding{
			Vector:       []float32{float32(i + 1)},
			ModelVersion: served,
			Dimensions:   1,
		}
	}
	return out
}

// refusedRequest reports whether the double must refuse before any wire
// call: empty input, or a negative or unlisted width.
func refusedRequest(profile types.ModelProfile, req types.EmbedRequest) bool {
	return len(req.Texts) == 0 || req.Dimensions < 0 || req.Dimensions != 0 && !slices.Contains(profile.Caps.Embed.Dimensions, req.Dimensions)
}

// refuseEmbedRequest mirrors the port's refusal order: empty input and a
// negative or unlisted width fail permanently before any wire call.
func refuseEmbedRequest(profile types.ModelProfile, req types.EmbedRequest) error {
	if refusedRequest(profile, req) {
		return &types.ModelError{Class: types.ClassPermanent, Provider: profile.Name, Err: errors.New("embed: request refused before transport")}
	}
	return nil
}

// embedWrongClassFor maps every provider failure onto the auth class,
// leaving local refusals to their own scenario.
func embedWrongClassFor(profile types.ModelProfile, fx Fixture) (types.Embedder, func() int) {
	e, count := newConforming(profile, fx)
	return wrongClassEmbedder{e}, count
}

type wrongClassEmbedder struct{ *conformingEmbedder }

func (e wrongClassEmbedder) Embed(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	resp, err := e.conformingEmbedder.Embed(ctx, req)
	if refusedRequest(e.profile, req) {
		return resp, err
	}
	if me, ok := errors.AsType[*types.ModelError](err); ok {
		me.Class = types.ClassAuth
	}
	return resp, err
}

// embedDropsRetryAfterFor strips RetryAfter from every ModelError.
func embedDropsRetryAfterFor(profile types.ModelProfile, fx Fixture) (types.Embedder, func() int) {
	e, count := newConforming(profile, fx)
	return dropsRetryAfterEmbedder{e}, count
}

type dropsRetryAfterEmbedder struct{ *conformingEmbedder }

func (e dropsRetryAfterEmbedder) Embed(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	resp, err := e.conformingEmbedder.Embed(ctx, req)
	if me, ok := errors.AsType[*types.ModelError](err); ok {
		me.RetryAfter = 0
	}
	return resp, err
}

// reversedOrderFor hands back the wire order untouched: the vectors keep
// the reverse index order the fixture replay produced.
func reversedOrderFor(profile types.ModelProfile, fx Fixture) (types.Embedder, func() int) {
	e, count := newConforming(profile, fx)
	return reversedOrderEmbedder{e}, count
}

type reversedOrderEmbedder struct{ *conformingEmbedder }

func (e reversedOrderEmbedder) Embed(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	resp, err := e.conformingEmbedder.Embed(ctx, req)
	if err == nil {
		slices.Reverse(resp.Vectors)
	}
	return resp, err
}

// aliasStampFor names the profile alias as the vector's model instead of
// the served version.
func aliasStampFor(profile types.ModelProfile, fx Fixture) (types.Embedder, func() int) {
	e, count := newConforming(profile, fx)
	return aliasStampEmbedder{e}, count
}

type aliasStampEmbedder struct{ *conformingEmbedder }

func (e aliasStampEmbedder) Embed(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	resp, err := e.conformingEmbedder.Embed(ctx, req)
	if err == nil {
		for i := range resp.Vectors {
			resp.Vectors[i].ModelVersion = e.profile.Name
		}
	}
	return resp, err
}

// servesEmptyFor forwards empty or unlisted requests to the wire instead
// of refusing them.
func servesEmptyFor(profile types.ModelProfile, fx Fixture) (types.Embedder, func() int) {
	e, count := newConforming(profile, fx)
	return servesEmptyEmbedder{e}, count
}

type servesEmptyEmbedder struct{ *conformingEmbedder }

func (e servesEmptyEmbedder) Embed(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	return e.serve(ctx, req)
}

// misclassifiedRefusalFor refuses empty or unlisted requests with the
// transient class instead of permanent.
func misclassifiedRefusalFor(profile types.ModelProfile, fx Fixture) (types.Embedder, func() int) {
	e, count := newConforming(profile, fx)
	return misclassifiedRefusalEmbedder{e}, count
}

type misclassifiedRefusalEmbedder struct{ *conformingEmbedder }

func (e misclassifiedRefusalEmbedder) Embed(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	if err := refuseEmbedRequest(e.profile, req); err != nil {
		me, _ := errors.AsType[*types.ModelError](err)
		me.Class = types.ClassTransient
		return types.EmbedResponse{}, me
	}
	return e.serve(ctx, req)
}
