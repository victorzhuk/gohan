package gohan

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// supervisionModel scripts one provider stream. It deliberately does not
// implement ProviderKeyIdentity; keyedModel adds the port.
type supervisionModel struct {
	profile types.ModelProfile
	gen     func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool

	mu      sync.Mutex
	entered int
}

func (m *supervisionModel) Profile() types.ModelProfile { return m.profile }

func (m *supervisionModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.mu.Lock()
	m.entered++
	m.mu.Unlock()
	return func(yield func(types.ModelChunk, error) bool) {
		m.gen(ctx, yield)
	}
}

func (m *supervisionModel) entries() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.entered
}

type keyedModel struct {
	*supervisionModel
	keyID string
}

func (m *keyedModel) ProviderKeyID() string { return m.keyID }

func TestRecipeAttemptSupervision(t *testing.T) {
	t.Run("model.recipe-primary-supervision", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			m := &supervisionModel{
				profile: types.ModelProfile{
					Name:    "stall",
					Timeout: types.ModelTimeout{FirstChunk: time.Second, Idle: 2 * time.Second},
				},
				gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					<-ctx.Done()
					return false
				},
			}
			s, err := testBuild(WithModels(m))
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			rc, err := s.RecipeModel("stall")
			if err != nil {
				t.Fatalf("RecipeModel: %v", err)
			}
			var last error
			for _, err := range rc.Call(context.Background(), types.ModelRequest{}) {
				if err != nil {
					last = err
				}
			}
			me, ok := errors.AsType[*types.ModelError](last)
			if !ok {
				t.Fatalf("err = %v, want a model error", last)
			}
			if me.Class != types.ClassTransient || me.Provider != "stall" {
				t.Fatalf("class = %v provider = %q, want transient from stall", me.Class, me.Provider)
			}
		})
	})

	t.Run("model.recipe-successor-idle", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			old := &supervisionModel{
				profile: types.ModelProfile{Name: "old", Successor: "new"},
				gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassDeprecated, Provider: "old"})
					return true
				},
			}
			succ := &supervisionModel{
				profile: types.ModelProfile{
					Name:    "new",
					Timeout: types.ModelTimeout{FirstChunk: 2 * time.Second, Idle: time.Second},
				},
				gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					if !yield(types.ModelChunk{Kind: types.DeltaText, Delta: "x"}, nil) {
						return false
					}
					<-ctx.Done()
					return false
				},
			}
			s, err := testBuild(WithModels(old, succ))
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			rc, err := s.RecipeModel("old")
			if err != nil {
				t.Fatalf("RecipeModel: %v", err)
			}
			chunks := 0
			var last error
			for _, err := range rc.Call(context.Background(), types.ModelRequest{}) {
				if err != nil {
					last = err
					continue
				}
				chunks++
			}
			if chunks != 1 {
				t.Fatalf("chunks = %d, want the one chunk before the stall", chunks)
			}
			me, ok := errors.AsType[*types.ModelError](last)
			if !ok {
				t.Fatalf("err = %v, want a model error", last)
			}
			if me.Class != types.ClassPermanent || me.Provider != "new" {
				t.Fatalf("class = %v provider = %q, want permanent from the successor", me.Class, me.Provider)
			}
		})
	})
}

func TestAttemptAdmissionWiring(t *testing.T) {
	t.Run("admission wraps native and recipe attempts with credential identities", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var (
				logMu sync.Mutex
				wraps []string
				entry []string
			)
			note := func(line string) {
				logMu.Lock()
				defer logMu.Unlock()
				entry = append(entry, line)
			}
			old := &supervisionModel{
				profile: types.ModelProfile{Name: "old", Successor: "new"},
				gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					note("old")
					yield(types.ModelChunk{}, &types.ModelError{Class: types.ClassDeprecated, Provider: "old"})
					return true
				},
			}
			succ := &supervisionModel{
				profile: types.ModelProfile{Name: "new"},
				gen: func(ctx context.Context, yield func(types.ModelChunk, error) bool) bool {
					note("new")
					return yield(types.ModelChunk{Kind: types.DeltaText, Delta: "x"}, nil)
				},
			}
			keyed := &keyedModel{supervisionModel: old, keyID: "key-a"}
			record := func(profile types.ModelProfile, credentialID string, next types.ModelFunc) types.ModelFunc {
				logMu.Lock()
				defer logMu.Unlock()
				wraps = append(wraps, profile.Name+"/"+credentialID)
				return next
			}

			s, err := testBuild(WithModels(keyed, succ), WithAttemptAdmission(record))
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			if got := providerKeyID(keyed); got != "key-a" {
				t.Fatalf("providerKeyID(keyed) = %q, want key-a", got)
			}
			if got := providerKeyID(succ); got != "" {
				t.Fatalf("providerKeyID(succ) = %q, want the anonymous key", got)
			}

			rc, err := s.RecipeModel("old")
			if err != nil {
				t.Fatalf("RecipeModel: %v", err)
			}
			for _, err := range rc.Call(context.Background(), types.ModelRequest{}) {
				if err != nil {
					t.Fatalf("recipe call: %v", err)
				}
			}
			cfg := &resolvedNativeConfig{
				model:    keyed,
				profile:  keyed.Profile(),
				plan:     StrategyPlan{ParallelTools: true, MaxParallelTools: 2},
				tools:    []types.Tool{},
				assemble: turnAssemble(nil),
				limits:   types.RunLimits{MaxTurns: 4, MaxToolCalls: 8},
			}
			tc := s.nativeTurnConfig(cfg)
			for _, err := range tc.model(context.Background(), types.ModelRequest{}) {
				if err != nil {
					t.Fatalf("native call: %v", err)
				}
			}

			wantWraps := []string{"old/key-a", "new/", "old/key-a", "new/"}
			logMu.Lock()
			gotWraps := append([]string(nil), wraps...)
			gotEntry := append([]string(nil), entry...)
			logMu.Unlock()
			for i, want := range wantWraps {
				if gotWraps[i] != want {
					t.Fatalf("wrap %d = %q, want %q", i, gotWraps[i], want)
				}
			}
			wantEntry := []string{"old", "new", "old", "new"}
			for i, want := range wantEntry {
				if gotEntry[i] != want {
					t.Fatalf("provider entry %d = %q, want %q", i, gotEntry[i], want)
				}
			}
			if keyed.entries() != 2 || succ.entries() != 2 {
				t.Fatalf("entries keyed=%d succ=%d, want 2 and 2", keyed.entries(), succ.entries())
			}
		})
	})
}
