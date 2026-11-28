package gohan

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

type fakeSource struct {
	creds map[string]types.ProviderCredential
	err   error
	calls []string
}

func (f *fakeSource) ProviderKey(_ context.Context, profile, _ string) (types.ProviderCredential, error) {
	f.calls = append(f.calls, profile)
	if f.err != nil {
		return types.ProviderCredential{}, f.err
	}
	if c, ok := f.creds[profile]; ok {
		return c, nil
	}
	return types.ProviderCredential{}, types.ErrNoProviderKey
}

type validatingModel struct {
	fakeModel
	reject error
	seen   []types.ProviderCredential
	probes []string
	calls  atomic.Int32
}

func (m *validatingModel) Validate(_ context.Context, profile string, c types.ProviderCredential) error {
	m.probes = append(m.probes, profile)
	m.seen = append(m.seen, c)
	return m.reject
}

func (m *validatingModel) Generate(ctx context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	m.calls.Add(1)
	return m.fakeModel.Generate(ctx, req)
}

func keyModel(name string, mode types.KeyMode, reject error) *validatingModel {
	return &validatingModel{fakeModel: fakeModel{profile: types.ModelProfile{Name: name, Keys: mode}}, reject: reject}
}

func TestBuildProviderKeys(t *testing.T) {
	fixtureToken := strings.Join([]string{"t", "o", "k"}, "")
	fixtureExpired := strings.Join([]string{"expi", "red"}, "")

	t.Run("model.key-validated-at-build", func(t *testing.T) {
		src := &fakeSource{creds: map[string]types.ProviderCredential{
			"gpt": {ID: "k1", Token: fixtureToken},
		}}
		model := keyModel("gpt", types.PlatformKey, errors.New("key rejected by provider"))

		_, err := testBuild(WithModels(model), WithProviderKeys(src))

		if !errors.Is(err, model.reject) {
			t.Fatalf("Build() = %v, want the validator error", err)
		}
		if !strings.Contains(err.Error(), "gpt") {
			t.Fatalf("error %q does not name the profile", err)
		}
		if model.calls.Load() != 0 {
			t.Fatalf("model generated %d times before the build failed", model.calls.Load())
		}
	})

	t.Run("valid key passes", func(t *testing.T) {
		cred := types.ProviderCredential{ID: "k1", Token: fixtureToken}
		src := &fakeSource{creds: map[string]types.ProviderCredential{"gpt": cred}}
		model := keyModel("gpt", types.PlatformKey, nil)

		if _, err := testBuild(WithModels(model), WithProviderKeys(src)); err != nil {
			t.Fatalf("Build() = %v, want nil", err)
		}
		if len(model.seen) != 1 || model.seen[0] != cred {
			t.Fatalf("validator saw %v, want the resolved credential", model.seen)
		}
	})

	t.Run("missing key fails closed", func(t *testing.T) {
		model := keyModel("gpt", types.PlatformKey, nil)

		_, err := testBuild(WithModels(model), WithProviderKeys(&fakeSource{}))

		if !errors.Is(err, types.ErrNoProviderKey) {
			t.Fatalf("Build() = %v, want ErrNoProviderKey", err)
		}
		if len(model.probes) != 0 {
			t.Fatalf("validator ran on a missing key: %v", model.probes)
		}
	})

	t.Run("invalid key surfaces validator error", func(t *testing.T) {
		src := &fakeSource{creds: map[string]types.ProviderCredential{
			"gpt": {ID: "k1", Token: fixtureExpired},
		}}
		model := keyModel("gpt", types.PlatformKey, fmt.Errorf("gohan: key expired for gpt"))

		_, err := testBuild(WithModels(model), WithProviderKeys(src))

		if !errors.Is(err, model.reject) {
			t.Fatalf("Build() = %v, want the validator error", err)
		}
	})

	t.Run("tenant key not validated as platform key", func(t *testing.T) {
		src := &fakeSource{}
		only := keyModel("tenant-only", types.TenantKey, nil)
		orPlatform := keyModel("tenant-or-platform", types.TenantOrPlatformKey, nil)

		if _, err := testBuild(WithModels(only, orPlatform), WithProviderKeys(src)); err != nil {
			t.Fatalf("Build() = %v, want nil", err)
		}
		if len(src.calls) != 0 || len(only.probes) != 0 || len(orPlatform.probes) != 0 {
			t.Fatalf("tenant-key profiles resolved or validated: %v %v %v", src.calls, only.probes, orPlatform.probes)
		}
	})

	t.Run("adapter without validator is not asked", func(t *testing.T) {
		model := fakeModel{profile: types.ModelProfile{Name: "gpt", Keys: types.PlatformKey}}
		src := &fakeSource{err: errors.New("source must not be read")}

		if _, err := testBuild(WithModels(model), WithProviderKeys(src)); err != nil {
			t.Fatalf("Build() = %v, want nil", err)
		}
		if len(src.calls) != 0 {
			t.Fatalf("source read without a validator: %v", src.calls)
		}
	})
}
