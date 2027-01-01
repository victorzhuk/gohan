package postgres_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestSetGeneratedTitle(t *testing.T) {
	ctx := context.Background()
	owner := types.Principal{
		Tenant:  "t-title",
		Subject: "u-title",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
	}
	writer := types.Principal{
		Tenant:  "t-title",
		Subject: "u-writer",
		Scopes:  []string{types.ScopeSessionWrite},
	}
	unscoped := types.Principal{Tenant: "t-title", Subject: "u-unscoped"}
	stranger := types.Principal{
		Tenant:  "t-other",
		Subject: "u-title",
		Scopes:  []string{types.ScopeSessionWrite},
	}
	ownerCtx := types.WithPrincipal(ctx, owner)

	t.Run("stores.pg-generated-title-cast-and-auth", func(t *testing.T) {
		db := newDB(t, fmt.Sprintf("title_%d", time.Now().UnixNano()))
		log := postgres.NewSessionLog(db)
		if _, err := log.Append(ownerCtx, "s-title", 0, types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "hi"}},
		}); err != nil {
			t.Fatalf("append: %v", err)
		}

		if _, err := log.SetGeneratedTitle(ctx, "s-title", "no principal"); err == nil {
			t.Fatal("SetGeneratedTitle without a principal succeeded")
		}
		if _, err := log.SetGeneratedTitle(types.WithPrincipal(ctx, stranger), "s-title", "stranger"); !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("cross-tenant SetGeneratedTitle err = %v, want ErrSessionForbidden", err)
		}
		if _, err := log.SetGeneratedTitle(types.WithPrincipal(ctx, unscoped), "s-title", "unscoped"); !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("unscoped SetGeneratedTitle err = %v, want ErrSessionForbidden", err)
		}
		meta, err := log.Meta(ownerCtx, "s-title")
		if err != nil {
			t.Fatalf("meta after refused writes: %v", err)
		}
		if meta.Title != "" || meta.TitleLocked {
			t.Fatalf("refused writes changed title: %q locked=%v", meta.Title, meta.TitleLocked)
		}

		ok, err := log.SetGeneratedTitle(types.WithPrincipal(ctx, writer), "s-title", "generated")
		if err != nil {
			t.Fatalf("SetGeneratedTitle: %v", err)
		}
		if !ok {
			t.Fatal("SetGeneratedTitle reported no write")
		}
		meta, err = log.Meta(ownerCtx, "s-title")
		if err != nil {
			t.Fatalf("meta after write: %v", err)
		}
		if meta.Title != "generated" || !meta.TitleLocked {
			t.Fatalf("title = %q locked=%v, want generated true", meta.Title, meta.TitleLocked)
		}

		ok, err = log.SetGeneratedTitle(ownerCtx, "s-title", "second")
		if err != nil {
			t.Fatalf("second SetGeneratedTitle: %v", err)
		}
		if ok {
			t.Fatal("second SetGeneratedTitle overwrote a locked title")
		}
		meta, err = log.Meta(ownerCtx, "s-title")
		if err != nil {
			t.Fatalf("meta after second write: %v", err)
		}
		if meta.Title != "generated" {
			t.Fatalf("title after second write = %q, want generated", meta.Title)
		}
	})

	t.Run("stores.pg-generated-title-rename-wins", func(t *testing.T) {
		db := newDB(t, fmt.Sprintf("title_rename_%d", time.Now().UnixNano()))
		log := postgres.NewSessionLog(db)
		if _, err := log.Append(ownerCtx, "s-rename", 0, types.Message{Role: types.RoleUser}); err != nil {
			t.Fatalf("append: %v", err)
		}
		renamed := "user title"
		if err := log.UpdateSession(ownerCtx, "s-rename", stores.SessionPatch{Title: &renamed}); err != nil {
			t.Fatalf("rename: %v", err)
		}
		ok, err := log.SetGeneratedTitle(ownerCtx, "s-rename", "late")
		if err != nil {
			t.Fatalf("SetGeneratedTitle after rename: %v", err)
		}
		if ok {
			t.Fatal("SetGeneratedTitle overwrote a user rename")
		}
		meta, err := log.Meta(ownerCtx, "s-rename")
		if err != nil {
			t.Fatalf("meta: %v", err)
		}
		if meta.Title != renamed {
			t.Fatalf("title = %q, want %q", meta.Title, renamed)
		}
	})
}
