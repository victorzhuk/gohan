package agui

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type fixedGuard struct {
	err error
}

func (g fixedGuard) Decide(context.Context, guards.GuardInput) (types.Decision[guards.GuardVerdict], error) {
	return types.Decision[guards.GuardVerdict]{Confidence: 1}, g.err
}

type rewriteGuard struct {
	blocks []types.Block
}

func (g rewriteGuard) Decide(context.Context, guards.GuardInput) (types.Decision[guards.GuardVerdict], error) {
	return types.Decision[guards.GuardVerdict]{
		Value:      guards.GuardVerdict{Action: guards.Rewrite, Blocks: g.blocks},
		Confidence: 1,
	}, nil
}

func TestState(t *testing.T) {
	t.Parallel()

	newSession := func(t *testing.T) (context.Context, *stores.MemorySessionLog) {
		t.Helper()
		log := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
		ctx := types.WithPrincipal(t.Context(), types.Principal{Subject: "u1", Tenant: "t1"})
		if _, err := log.Append(ctx, "s1", 0, types.Message{
			ID:     "m1",
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "hi"}},
		}); err != nil {
			t.Fatalf("Append: %v", err)
		}
		return ctx, log
	}

	state := json.RawMessage(`{"goal":"book"}`)

	t.Run("guard nil guard passes", func(t *testing.T) {
		t.Parallel()

		ctx, _ := newSession(t)
		got, err := guardClientState(ctx, nil, state)
		if err != nil || string(got) != string(state) {
			t.Fatalf("guardClientState = %s, %v; want unchanged state", got, err)
		}
	})

	t.Run("guard empty state passes", func(t *testing.T) {
		t.Parallel()

		ctx, _ := newSession(t)
		got, err := guardClientState(ctx, fixedGuard{err: errors.New("no")}, nil)
		if err != nil || len(got) != 0 {
			t.Fatalf("guardClientState = %s, %v; want empty, nil", got, err)
		}
	})

	t.Run("guard blocks", func(t *testing.T) {
		t.Parallel()

		ctx, _ := newSession(t)
		guardErr := errors.New("secret detected")
		_, err := guardClientState(ctx, fixedGuard{err: guardErr}, state)
		var gb *types.GuardBlockedError
		if !errors.As(err, &gb) {
			t.Fatalf("guardClientState = %v, want *types.GuardBlockedError", err)
		}
		if gb.Stage != types.StageInput || gb.Reason != "secret detected" || !errors.Is(err, guardErr) {
			t.Fatalf("blocked = %+v, want StageInput reason %q wrapping the guard error", gb, "secret detected")
		}
	})

	t.Run("guard passes", func(t *testing.T) {
		t.Parallel()

		ctx, _ := newSession(t)
		got, err := guardClientState(ctx, fixedGuard{}, state)
		if err != nil || string(got) != string(state) {
			t.Fatalf("guardClientState = %s, %v; want unchanged state", got, err)
		}
	})

	t.Run("guard rewrite returns rewritten state", func(t *testing.T) {
		t.Parallel()

		ctx, _ := newSession(t)
		rewritten := `{"goal":"read"}`
		got, err := guardClientState(ctx, rewriteGuard{blocks: []types.Block{types.Text{Text: rewritten}}}, state)
		if err != nil || string(got) != rewritten {
			t.Fatalf("guardClientState = %s, %v; want %s", got, err, rewritten)
		}
	})

	t.Run("guard rewrite rejects invalid JSON", func(t *testing.T) {
		t.Parallel()

		ctx, _ := newSession(t)
		_, err := guardClientState(ctx, rewriteGuard{blocks: []types.Block{types.Text{Text: "{bad"}}}, state)
		if !errors.Is(err, types.ErrInputInvalid) {
			t.Fatalf("guardClientState = %v, want ErrInputInvalid", err)
		}
	})

	t.Run("guard rewrite rejects non-text block", func(t *testing.T) {
		t.Parallel()

		ctx, _ := newSession(t)
		_, err := guardClientState(ctx, rewriteGuard{blocks: []types.Block{nil}}, state)
		if !errors.Is(err, types.ErrInputInvalid) {
			t.Fatalf("guardClientState = %v, want ErrInputInvalid", err)
		}
	})

	t.Run("state round-trip bumps version", func(t *testing.T) {
		t.Parallel()

		ctx, log := newSession(t)
		value, version, err := clientState(ctx, log, "s1")
		if err != nil || value != nil || version != 0 {
			t.Fatalf("clientState = %s, %d, %v; want nil, 0, nil", value, version, err)
		}
		got, err := replaceClientState(ctx, log, "s1", state)
		if err != nil || got != 1 {
			t.Fatalf("replaceClientState = %d, %v; want 1, nil", got, err)
		}
		value, version, err = clientState(ctx, log, "s1")
		if err != nil || string(value) != string(state) || version != 1 {
			t.Fatalf("clientState = %s, %d, %v; want %s, 1, nil", value, version, err, state)
		}
		next := json.RawMessage(`{"goal":"fly"}`)
		got, err = replaceClientState(ctx, log, "s1", next)
		if err != nil || got != 2 {
			t.Fatalf("replaceClientState = %d, %v; want 2, nil", got, err)
		}
		value, _, err = clientState(ctx, log, "s1")
		if err != nil || string(value) != string(next) {
			t.Fatalf("clientState = %s, %v; want %s, nil", value, err, next)
		}
	})

	t.Run("replace empty state keeps version", func(t *testing.T) {
		t.Parallel()

		ctx, log := newSession(t)
		if _, err := replaceClientState(ctx, log, "s1", state); err != nil {
			t.Fatalf("replaceClientState: %v", err)
		}
		got, err := replaceClientState(ctx, log, "s1", nil)
		if err != nil || got != 1 {
			t.Fatalf("replaceClientState = %d, %v; want 1, nil", got, err)
		}
		value, version, err := clientState(ctx, log, "s1")
		if err != nil || string(value) != string(state) || version != 1 {
			t.Fatalf("clientState = %s, %d, %v; want %s, 1, nil", value, version, err, state)
		}
	})

	t.Run("replace nil meta is no-op", func(t *testing.T) {
		t.Parallel()

		ctx, _ := newSession(t)
		got, err := replaceClientState(ctx, nil, "s1", state)
		if got != 0 || err != nil {
			t.Fatalf("replaceClientState = %d, %v; want 0, nil", got, err)
		}
	})
}
