//go:build full

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestUpdateSessionHoldScope(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, bindSchema("holdscope"))
	noHold := types.Principal{
		Subject: bindPrincipal.Subject,
		Tenant:  bindPrincipal.Tenant,
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
	}
	s := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(noHold)))
	if _, err := s.Append(ctx, "s-hold", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append session: %v", err)
	}

	hold := "awaiting approval"
	title := "renamed"
	if err := s.UpdateSession(ctx, "s-hold", stores.SessionPatch{Title: &title, Hold: &hold}); !errors.Is(err, stores.ErrHoldScopeMissing) {
		t.Fatalf("hold without session:hold: %v, want ErrHoldScopeMissing", err)
	}
	meta, err := s.Meta(ctx, "s-hold")
	if err != nil {
		t.Fatalf("meta after refused hold: %v", err)
	}
	if meta.Hold != "" || meta.Title == title {
		t.Fatalf("refused hold wrote state: hold %q title %q", meta.Hold, meta.Title)
	}

	holder := types.Principal{
		Subject: bindPrincipal.Subject,
		Tenant:  bindPrincipal.Tenant,
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, types.ScopeSessionHold},
	}
	sh := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(holder)))
	if err := sh.UpdateSession(ctx, "s-hold", stores.SessionPatch{Hold: &hold}); err != nil {
		t.Fatalf("hold with session:hold: %v", err)
	}
	meta, err = sh.Meta(ctx, "s-hold")
	if err != nil {
		t.Fatalf("meta after hold: %v", err)
	}
	if meta.Hold != hold {
		t.Fatalf("hold = %q, want %q", meta.Hold, hold)
	}
}
