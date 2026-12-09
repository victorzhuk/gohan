package conformance

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// embedScenarioIDs are the scenario IDs the Embed suite owns, in run order.
var embedScenarioIDs = []string{
	"model.embed-error-classes",
	"model.embed-retry-after",
	"model.embed-order-preserved",
	"model.embed-provenance",
	"model.embed-empty-refused",
}

// EmbedScenarios runs shared embedder behavior under registered scenario
// IDs. newEmbedder builds the embedder under test for one scenario profile
// and fixture replay, together with a counter of the requests that reached
// the wire; the suite asserts exact counts on the refusal and rate-limit
// paths, where the adapter must act before or without a second send.
func EmbedScenarios(t *testing.T, newEmbedder func(types.ModelProfile, Fixture) (types.Embedder, func() int), fixtures Fixtures) {
	t.Helper()
	runEmbedScenarios(testingTB{t}, newEmbedder, fixtures)
}

func runEmbedScenarios(tb conformanceTB, newEmbedder func(types.ModelProfile, Fixture) (types.Embedder, func() int), fixtures Fixtures) {
	tb.Helper()

	// serveFixture is the recorded success the harness replays: its usage
	// names the model version the provider served, which the drift, order
	// and provenance scenarios observe.
	var serveFixture Fixture
	for _, fx := range fixtures {
		if fx.Kind == FixtureUsage && fx.Usage != nil && fx.Usage.ModelVersion != "" {
			serveFixture = fx
			break
		}
	}

	dims := []int{1536}
	single := types.EmbedRequest{Texts: []string{"alpha"}}

	tb.Run("model.embed-error-classes", func(tb conformanceTB) {
		profile := embedProfile(false, dims)
		for _, fx := range fixtures {
			if fx.Kind != FixtureError {
				continue
			}
			emb, _ := newEmbedder(profile, fx)
			_, err := emb.Embed(context.Background(), single)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok {
				tb.Errorf("%s (status %d, code %q) was swallowed or mistyped, want *ModelError class %d", fx.Name, fx.Status, fx.Code, fx.Class)
				continue
			}
			if me.Class != fx.Class {
				tb.Errorf("class %d, want %d for %s", me.Class, fx.Class, fx.Name)
			}
		}
		if serveFixture.Usage == nil {
			return
		}
		emb, _ := newEmbedder(embedProfile(true, dims), serveFixture)
		_, err := emb.Embed(context.Background(), single)
		me, ok := errors.AsType[*types.ModelError](err)
		if !ok {
			tb.Errorf("served model %q under a strict pinned profile without a *ModelError, want class %d", serveFixture.Usage.ModelVersion, types.ClassVersionDrift)
			return
		}
		if me.Class != types.ClassVersionDrift {
			tb.Errorf("class %d, want %d when the served model leaves the pinned version", me.Class, types.ClassVersionDrift)
		}
	})

	tb.Run("model.embed-retry-after", func(tb conformanceTB) {
		profile := embedProfile(false, dims)
		for _, fx := range fixtures {
			if fx.Kind != FixtureError || fx.RetryAfter <= 0 {
				continue
			}
			emb, count := newEmbedder(profile, fx)
			_, err := emb.Embed(context.Background(), single)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok {
				tb.Errorf("%s was swallowed or mistyped, want *ModelError", fx.Name)
				continue
			}
			if me.RetryAfter != fx.RetryAfter {
				tb.Errorf("RetryAfter %s, want %s for %s", me.RetryAfter, fx.RetryAfter, fx.Name)
			}
			if n := count(); n != 1 {
				tb.Errorf("%d wire requests for %s, want 1: a rate limited call is never retried", n, fx.Name)
			}
		}
	})

	tb.Run("model.embed-order-preserved", func(tb conformanceTB) {
		profile := embedProfile(false, dims)
		for _, fx := range fixtures {
			if fx.Kind != FixtureUsage {
				continue
			}
			emb, _ := newEmbedder(profile, fx)
			texts := []string{"alpha", "beta", "gamma", "delta"}
			resp, err := emb.Embed(context.Background(), types.EmbedRequest{Texts: texts})
			if err != nil {
				tb.Errorf("embed of %d texts failed: %v", len(texts), err)
				continue
			}
			if len(resp.Vectors) != len(texts) {
				tb.Errorf("%d vectors, want %d", len(resp.Vectors), len(texts))
				continue
			}
			for i, v := range resp.Vectors {
				if len(v.Vector) == 0 || v.Vector[0] != float32(i+1) {
					tb.Errorf("position %d carries %v, want [%d]: response order must follow request order", i, v.Vector, i+1)
				}
			}
		}
	})

	tb.Run("model.embed-provenance", func(tb conformanceTB) {
		profile := embedProfile(false, dims)
		for _, fx := range fixtures {
			if fx.Kind != FixtureUsage || fx.Usage == nil {
				continue
			}
			emb, _ := newEmbedder(profile, fx)
			resp, err := emb.Embed(context.Background(), types.EmbedRequest{Texts: []string{"alpha", "beta"}})
			if err != nil {
				tb.Errorf("embed failed: %v", err)
				continue
			}
			if len(resp.Vectors) != 2 {
				tb.Errorf("%d vectors, want 2", len(resp.Vectors))
				continue
			}
			for i, v := range resp.Vectors {
				if v.ModelVersion != fx.Usage.ModelVersion {
					tb.Errorf("vector %d names model %q, want the served %q, not the profile alias %q", i, v.ModelVersion, fx.Usage.ModelVersion, profile.Name)
				}
				if v.Dimensions != len(v.Vector) {
					tb.Errorf("vector %d reports %d dimensions over %d values", i, v.Dimensions, len(v.Vector))
				}
			}
		}
	})

	tb.Run("model.embed-empty-refused", func(tb conformanceTB) {
		profile := embedProfile(false, dims)
		refusals := []types.EmbedRequest{
			{Texts: nil},
			{Texts: []string{}},
			{Texts: []string{"alpha"}, Dimensions: -1},
			{Texts: []string{"alpha"}, Dimensions: 1},
		}
		for _, req := range refusals {
			emb, count := newEmbedder(profile, serveFixture)
			_, err := emb.Embed(context.Background(), req)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok {
				tb.Errorf("refusal of %d texts at dimensions %d is %T, want a permanent *ModelError", len(req.Texts), req.Dimensions, err)
				continue
			}
			if me.Class != types.ClassPermanent {
				tb.Errorf("class %d, want %d for %d texts at dimensions %d", me.Class, types.ClassPermanent, len(req.Texts), req.Dimensions)
			}
			if n := count(); n != 0 {
				tb.Errorf("%d wire requests for a refused call, want 0", n)
			}
		}
	})
}

// embedProfile builds the profile one scenario drives: the suite controls
// version strictness, the served vector widths and the platform key mode,
// while the harness behind newEmbedder owns the key source itself. The
// alias differs from any served model a fixture names, so provenance can
// tell them apart.
func embedProfile(strict bool, dims []int) types.ModelProfile {
	return types.ModelProfile{
		Name:    "embed-conformance",
		Version: "pinned-v1",
		Caps: types.Caps{
			StrictVersion: strict,
			Embed:         types.EmbedCaps{Dimensions: dims},
		},
		Keys: types.PlatformKey,
	}
}
