//go:build full

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/adapter/postgres"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestNotesRetention(t *testing.T) {
	ctx := retentionCtx("t1", "u1")
	db := newDB(t, bindSchema("notes_retention"))
	notes := postgres.NewNotes(db)
	owner := types.Principal{
		Tenant: "t1", Subject: "u1",
		Scopes: []string{"session:read", "session:write", "session:hold"},
	}
	sessions := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(fixedPrincipal(owner)),
		postgres.WithSessionDependents(notes),
	)
	key := stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: "expired-session"}
	held := key
	held.Session = "held-session"
	explicit := key
	explicit.Session = "explicit-delete"
	other := key
	other.Tenant = "t2"
	for _, k := range []stores.NotesKey{key, held, explicit} {
		if _, err := sessions.Append(ctx, k.Session, 0, types.Message{Role: types.RoleUser}); err != nil {
			t.Fatal(err)
		}
	}
	hold := "case-42"
	if err := sessions.UpdateSession(ctx, held.Session, stores.SessionPatch{Hold: &hold}); err != nil {
		t.Fatal(err)
	}
	for _, k := range []stores.NotesKey{key, held, explicit, other} {
		if _, err := notes.Write(ctx, k, 0, "notes"); err != nil {
			t.Fatal(err)
		}
	}
	if err := sessions.Delete(ctx, explicit.Session); err != nil {
		t.Fatal(err)
	}
	assertNoteVersion(t, notes, explicit, 0)
	written := noteWrittenAt(t, db, key)
	if _, err := db.Pool().Exec(ctx,
		`UPDATE notes_record SET written_at = $1 WHERE tenant = $2 AND session = $3`,
		written, held.Tenant, held.Session,
	); err != nil {
		t.Fatal(err)
	}
	now := written.Add(100 * 24 * time.Hour)
	stack, err := gohan.Build(
		gohan.WithTenant(types.Tenant{ID: key.Tenant}),
		gohan.WithStores(stores.Stores{Notes: notes, SessionLog: sessions}),
		gohan.WithRetentionClock(func() time.Time { return now }),
	)
	if err != nil {
		t.Fatal(err)
	}
	if report, err := stack.Maintain(ctx); err != nil || report.Purged["sessions"] != 1 || report.Purged["notes"] != 0 {
		t.Fatalf("conversation sweep = (%+v, %v)", report, err)
	}
	if _, err := sessions.RetentionSession(ctx, key.Session); !errors.Is(err, stores.ErrSessionNotFound) {
		t.Fatalf("purged session: %v", err)
	}
	assertNoteVersion(t, notes, key, 1)

	now = written.Add(stores.DefaultRetentionPolicy.Working)
	if report, err := stack.Maintain(ctx); err != nil || report.Purged["notes"] != 1 {
		t.Fatalf("working sweep = (%+v, %v), want one note expired at cutoff", report, err)
	}
	assertNoteVersion(t, notes, key, 0)
	assertNoteVersion(t, notes, held, 1)
	assertNoteVersion(t, notes, other, 1)
	if n, err := notes.PurgeNotes(ctx, key.Tenant, now.AddDate(1, 0, 0), nil); err != nil || n != 0 {
		t.Fatalf("direct expiry of held notes = (%d, %v), want no deletion", n, err)
	}
	if _, err := notes.Write(ctx, key, 0, "orphan"); err != nil {
		t.Fatal(err)
	}
	if _, err := stack.EraseSubject(ctx, key.Tenant, key.Subject); err != nil {
		t.Fatal(err)
	}
	assertNoteVersion(t, notes, key, 0)
	assertNoteVersion(t, notes, held, 1)
	assertNoteVersion(t, notes, other, 1)
	reused := other
	reused.Session = held.Session
	if _, err := notes.Write(ctx, reused, 0, "other tenant"); err != nil {
		t.Fatal(err)
	}
	if n, err := notes.PurgeNotes(ctx, other.Tenant, now, nil); err != nil || n != 2 {
		t.Fatalf("expiry in other tenant = (%d, %v), want both notes removed", n, err)
	}
	assertNoteVersion(t, notes, reused, 0)
	assertNoteVersion(t, notes, held, 1)
}

func TestNotesRetentionMigration(t *testing.T) {
	ctx := t.Context()
	dsn := dsn(t)
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	schema := bindSchema("notes_upgrade")
	if _, err := postgres.Migrate(ctx, pool, postgres.MigrateOptions{Schema: schema, TargetVersion: 11}); err != nil {
		t.Fatal(err)
	}
	db, err := postgres.New(ctx, dsn, postgres.WithSchema(schema))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	notes := postgres.NewNotes(db)
	key := stores.NotesKey{Scope: stores.ScopeSubject, Tenant: "t1", Subject: "u1"}
	if _, err := notes.Write(ctx, key, 0, "legacy"); err != nil {
		t.Fatal(err)
	}
	if _, err := notes.PurgeNotes(ctx, key.Tenant, time.Time{}, nil); !errors.Is(err, types.ErrSchemaTooOld) {
		t.Fatalf("expiry before migration = %v, want schema error", err)
	}
	var before time.Time
	if err := db.Pool().QueryRow(ctx, "SELECT clock_timestamp()").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := postgres.Migrate(ctx, pool, postgres.MigrateOptions{Schema: schema, TargetVersion: 12}); err != nil {
		t.Fatal(err)
	}
	written := noteWrittenAt(t, db, key)
	if written.Before(before) {
		t.Fatalf("upgraded write time = %v, want at or after %v", written, before)
	}
	assertNoteVersion(t, notes, key, 1)
	if _, err := notes.Write(ctx, key, 1, "updated"); err != nil {
		t.Fatal(err)
	}
	if updated := noteWrittenAt(t, db, key); !updated.After(written) {
		t.Fatalf("updated write time = %v, want later than %v", updated, written)
	}
	if _, err := notes.Write(ctx, key, 1, "stale"); !errors.Is(err, types.ErrVersionConflict) {
		t.Fatalf("stale update = %v, want version conflict", err)
	}
}

func TestRetainedNotesSessionReuse(t *testing.T) {
	first := retentionCtx("t1", "u1")
	second := retentionCtx("t2", "u1")
	db := newDB(t, bindSchema("notes_reuse"))
	notes := postgres.NewNotes(db)
	sessions := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(types.PrincipalFrom),
		postgres.WithSessionDependents(notes),
	)
	stack, err := gohan.Build(
		gohan.WithTenant(types.Tenant{ID: "t1"}),
		gohan.WithStores(stores.Stores{Notes: notes, SessionLog: sessions}),
	)
	if err != nil {
		t.Fatal(err)
	}
	old := stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: "reused"}
	reused := old
	reused.Tenant = "t2"
	seed := func(ctx context.Context, key stores.NotesKey) {
		t.Helper()
		if _, err := sessions.Append(ctx, key.Session, 0, types.Message{Role: types.RoleUser}); err != nil {
			t.Fatal(err)
		}
		if _, err := notes.Write(ctx, key, 0, "notes"); err != nil {
			t.Fatal(err)
		}
	}
	seed(first, old)
	if n, err := sessions.PurgeSession(first, old.Tenant, old.Session); err != nil || n != 1 {
		t.Fatalf("retention purge = (%d, %v), want one session removed", n, err)
	}
	seed(second, reused)
	if err := sessions.Delete(second, reused.Session); err != nil {
		t.Fatal(err)
	}
	assertNoteVersion(t, notes, old, 1)
	assertNoteVersion(t, notes, reused, 0)

	seed(second, reused)
	if _, err := stack.EraseSubject(second, reused.Tenant, reused.Subject); err != nil {
		t.Fatal(err)
	}
	assertNoteVersion(t, notes, old, 1)
	assertNoteVersion(t, notes, reused, 0)

	seed(second, reused)
	if _, err := stack.EraseSubject(first, old.Tenant, old.Subject); err != nil {
		t.Fatal(err)
	}
	assertNoteVersion(t, notes, old, 0)
	assertNoteVersion(t, notes, reused, 1)
}

func assertNoteVersion(t *testing.T, notes *postgres.Notes, key stores.NotesKey, want int64) {
	t.Helper()
	if _, version, err := notes.Read(t.Context(), key); err != nil || version != want {
		t.Fatalf("note %v version = (%d, %v), want %d", key, version, err, want)
	}
}

func noteWrittenAt(t *testing.T, db *postgres.DB, key stores.NotesKey) time.Time {
	t.Helper()
	var written time.Time
	if err := db.Pool().QueryRow(t.Context(),
		`SELECT written_at FROM notes_record WHERE scope = $1 AND tenant = $2 AND subject = $3 AND session = $4`,
		int(key.Scope), key.Tenant, key.Subject, key.Session,
	).Scan(&written); err != nil {
		t.Fatal(err)
	}
	return written
}
