//go:build full

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestSessionControlSeam(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, bindSchema("sessioncontrol"))
	owner := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
	if _, err := owner.Append(ctx, "s1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append session: %v", err)
	}

	t.Run("authorized write", func(t *testing.T) {
		operator := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(types.Principal{
			Subject: "operator",
			Tenant:  bindPrincipal.Tenant,
			Scopes:  []string{types.ScopeSessionControl},
		})))
		title := "support call"
		if err := owner.UpdateSession(ctx, "s1", stores.SessionPatch{Title: &title}); err != nil {
			t.Fatalf("title session: %v", err)
		}
		if err := operator.SetControl(ctx, "s1", stores.ControlHuman); err != nil {
			t.Fatalf("set control with session:control: %v", err)
		}
		control, err := owner.Control(ctx, "s1")
		if err != nil {
			t.Fatalf("control after write: %v", err)
		}
		if control != stores.ControlHuman {
			t.Fatalf("control = %v, want ControlHuman", control)
		}
		meta, err := owner.Meta(ctx, "s1")
		if err != nil {
			t.Fatalf("meta after write: %v", err)
		}
		if meta.Control != stores.ControlHuman {
			t.Fatalf("meta control = %v, want ControlHuman", meta.Control)
		}
		if meta.Title != title {
			t.Fatalf("title = %q, want %q", meta.Title, title)
		}
	})

	t.Run("scope rejection", func(t *testing.T) {
		auditor := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(types.Principal{
			Subject: "auditor",
			Tenant:  bindPrincipal.Tenant,
			Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
		})))
		if err := auditor.SetControl(ctx, "s1", stores.ControlAgent); !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("set control without session:control: %v, want ErrSessionForbidden", err)
		}
		control, err := owner.Control(ctx, "s1")
		if err != nil {
			t.Fatalf("control after refused write: %v", err)
		}
		if control != stores.ControlHuman {
			t.Fatalf("refused write changed control to %v", control)
		}
	})

	t.Run("handoff request admits session write", func(t *testing.T) {
		if _, err := owner.Append(ctx, "s2", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
			t.Fatalf("append session: %v", err)
		}
		writer := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(types.Principal{
			Subject: "writer",
			Tenant:  bindPrincipal.Tenant,
			Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
		})))
		if err := writer.SetControl(ctx, "s2", stores.ControlHandoffRequested); err != nil {
			t.Fatalf("set handoff requested with session:write: %v", err)
		}
		if err := writer.SetControl(ctx, "s2", stores.ControlHuman); !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("set control human with session:write: %v, want ErrSessionForbidden", err)
		}
		if err := writer.SetControl(ctx, "s2", stores.ControlAgent); !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("set control agent with session:write: %v, want ErrSessionForbidden", err)
		}
		control, err := owner.Control(ctx, "s2")
		if err != nil {
			t.Fatalf("control after writes: %v", err)
		}
		if control != stores.ControlHandoffRequested {
			t.Fatalf("control = %v, want ControlHandoffRequested", control)
		}
	})

	t.Run("absent session", func(t *testing.T) {
		control, err := owner.Control(ctx, "s-missing")
		if err != nil {
			t.Fatalf("control of absent session: %v", err)
		}
		if control != stores.ControlAgent {
			t.Fatalf("control = %v, want ControlAgent", control)
		}
	})
}

// TestSessionControlReadTakesNoRowLock pins the control read's locking: a
// session row locked by another transaction must not block Control, so an
// entry's control gate cannot queue behind a writer.
func TestSessionControlReadTakesNoRowLock(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, bindSchema("sessioncontrollock"))
	owner := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
	if _, err := owner.Append(ctx, "s2", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append session: %v", err)
	}

	tx, err := db.Pool().Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := tx.Exec(ctx, "SELECT session_id FROM "+db.Schema()+".session_record WHERE session_id = $1 FOR UPDATE", "s2"); err != nil {
		t.Fatalf("lock row: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })

	rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	control, err := owner.Control(rctx, "s2")
	if err != nil {
		t.Fatalf("control under a held row lock: %v", err)
	}
	if control != stores.ControlAgent {
		t.Fatalf("control = %v, want ControlAgent", control)
	}
}
