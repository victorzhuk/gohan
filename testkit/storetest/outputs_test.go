package storetest

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type fakeOutputs struct {
	mu     sync.Mutex
	blobs  map[string][]byte
	claims map[string]map[string]types.Principal
	held   map[string]bool
}

func newFakeOutputs(_ *testing.T) (OutputsStore, func(string, bool)) {
	f := &fakeOutputs{
		blobs:  map[string][]byte{},
		claims: map[string]map[string]types.Principal{},
		held:   map[string]bool{},
	}
	return f, func(sessionID string, held bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.held[sessionID] = held
	}
}

func (f *fakeOutputs) Put(_ context.Context, ri types.RunInfo, content []types.Block) (string, error) {
	ref := fmt.Sprintf("%v", content)
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.blobs[ref]; !ok {
		f.blobs[ref] = []byte(ref)
		f.claims[ref] = map[string]types.Principal{}
	}
	f.claims[ref][ri.SessionID] = ri.Principal
	return ref, nil
}

func (f *fakeOutputs) Get(_ context.Context, ref string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.blobs[ref]
	if !ok {
		return nil, stores.ErrOutputNotFound
	}
	return append([]byte(nil), data...), nil
}

func (f *fakeOutputs) DeleteSessionDependents(_ context.Context, sessionID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ref, claims := range f.claims {
		delete(claims, sessionID)
		if len(claims) == 0 {
			delete(f.claims, ref)
			delete(f.blobs, ref)
		}
	}
	return nil
}

func (f *fakeOutputs) EraseSubject(_ context.Context, tenant, subject string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	removed := 0
	for ref, claims := range f.claims {
		for session, p := range claims {
			if p.Tenant != tenant || p.Subject != subject || f.held[session] {
				continue
			}
			delete(claims, session)
		}
		if len(claims) == 0 {
			delete(f.claims, ref)
			delete(f.blobs, ref)
			removed++
		}
	}
	return removed, nil
}

func newMemoryOutputsFixture(t *testing.T) (OutputsStore, func(string, bool)) {
	t.Helper()
	principal := types.Principal{
		Tenant:  outputTenant,
		Subject: outputSubject,
		Scopes: []string{
			types.ScopeSessionRead,
			types.ScopeSessionWrite,
			types.ScopeSessionHold,
		},
	}
	outs := stores.NewMemoryOutputs()
	slog := stores.NewMemorySessionLog(
		stores.WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
			return principal, true
		}),
		stores.WithSessionDependents(outs),
	)
	ctx := context.Background()
	setHeld := func(sessionID string, held bool) {
		t.Helper()
		if _, err := slog.Load(ctx, sessionID); err != nil {
			if _, err := slog.Append(ctx, sessionID, 0, types.Message{
				Role:   types.RoleUser,
				Blocks: []types.Block{types.Text{Text: "hi"}},
			}); err != nil {
				t.Fatalf("seed session %s: %v", sessionID, err)
			}
		}
		hold := ""
		if held {
			hold = "case-1"
		}
		if err := slog.UpdateSession(ctx, sessionID, stores.SessionPatch{Hold: &hold}); err != nil {
			t.Fatalf("set hold %s=%v: %v", sessionID, held, err)
		}
	}
	return outs, setHeld
}

func TestStoretestOutputs(t *testing.T) {
	Outputs(t, newFakeOutputs)
	Outputs(t, newMemoryOutputsFixture)
}
