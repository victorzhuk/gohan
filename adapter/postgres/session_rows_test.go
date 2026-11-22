//go:build full

package postgres_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func rowsPrincipalStore(t *testing.T, db *postgres.DB) *postgres.SessionLog {
	t.Helper()
	return postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
		postgres.WithRowOnlyWrites())
}

func rowsReadStore(t *testing.T, db *postgres.DB) *postgres.SessionLog {
	t.Helper()
	return postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
		postgres.WithHistoryRows())
}

func cutOver(t *testing.T, ctx context.Context, db *postgres.DB) {
	t.Helper()
	if err := postgres.WriteHistoryBarrier(ctx, db.Pool(), db.Schema(), postgres.HistoryBarrier{CutoverAt: time.Now().UTC()}); err != nil {
		t.Fatalf("write history barrier: %v", err)
	}
}

func poisonHistory(t *testing.T, ctx context.Context, db *postgres.DB, sessionID string) {
	t.Helper()
	if _, err := db.Pool().Exec(ctx,
		`UPDATE `+db.Schema()+`.session_record SET history = '"poison"'::jsonb WHERE session_id = $1`, sessionID); err != nil {
		t.Fatalf("poison history: %v", err)
	}
}

func sessionVersion(t *testing.T, db *postgres.DB, sessionID string) int64 {
	t.Helper()
	return int64(count(t, db, `SELECT version FROM `+db.Schema()+`.session_record WHERE session_id = $1`, sessionID))
}

func TestSessionRows(t *testing.T) {
	ctx := context.Background()

	t.Run("stores.session-append-cost-bounded", func(t *testing.T) {
		db := newDB(t, bindSchema("rowcost"))
		bridge := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		for i := range 2 {
			if _, err := bridge.Append(ctx, "a", int64(i), historyMessage("a-seed")); err != nil {
				t.Fatalf("seed a %d: %v", i, err)
			}
		}
		for i := range 60 {
			if _, err := bridge.Append(ctx, "b", int64(i), historyMessage("b-seed")); err != nil {
				t.Fatalf("seed b %d: %v", i, err)
			}
		}
		cutOver(t, ctx, db)

		rows := rowsPrincipalStore(t, db)
		poisonHistory(t, ctx, db, "a")
		poisonHistory(t, ctx, db, "b")

		version, err := rows.Append(ctx, "a", 2, historyMessage("a-new"))
		if err != nil {
			t.Fatalf("row append a: %v", err)
		}
		if version != 3 {
			t.Fatalf("append a version %d, want 3", version)
		}
		version, err = rows.Append(ctx, "b", 60, historyMessage("b-new"))
		if err != nil {
			t.Fatalf("row append b: %v", err)
		}
		if version != 61 {
			t.Fatalf("append b version %d, want 61", version)
		}

		reader := rowsReadStore(t, db)
		h, err := reader.Load(ctx, "a")
		if err != nil {
			t.Fatal(err)
		}
		if h.Version != 3 || len(h.Messages) != 3 {
			t.Fatalf("a loaded version %d len %d, want 3 len 3", h.Version, len(h.Messages))
		}
		if got := blockText(t, h.Messages[2]); got != "a-new" {
			t.Fatalf("last a message %q, want a-new", got)
		}
		h, err = reader.Load(ctx, "b")
		if err != nil {
			t.Fatal(err)
		}
		if h.Version != 61 || len(h.Messages) != 61 {
			t.Fatalf("b loaded version %d len %d, want 61 len 61", h.Version, len(h.Messages))
		}
		if got := blockText(t, h.Messages[60]); got != "b-new" {
			t.Fatalf("last b message %q, want b-new", got)
		}
		for i, m := range h.Messages[:60] {
			if got := blockText(t, m); got != "b-seed" {
				t.Fatalf("b message %d = %q, want b-seed", i, got)
			}
		}
	})

	t.Run("stores.pg-row-append-conflict", func(t *testing.T) {
		db := newDB(t, bindSchema("rowconflict"))
		bridge := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		version := seedSession(t, ctx, bridge, "s1")
		cutOver(t, ctx, db)

		rows := rowsPrincipalStore(t, db)
		start := make(chan struct{})
		errc := make(chan error, 2)
		var wg sync.WaitGroup
		for _, text := range []string{"one", "two"} {
			wg.Add(1)
			go func(text string) {
				defer wg.Done()
				<-start
				_, err := rows.Append(ctx, "s1", version, historyMessage(text))
				errc <- err
			}(text)
		}
		close(start)
		wg.Wait()
		close(errc)

		winners, losers := 0, 0
		for err := range errc {
			switch {
			case err == nil:
				winners++
			case errors.Is(err, types.ErrVersionConflict):
				losers++
			default:
				t.Fatalf("append error %v, want nil or types.ErrVersionConflict", err)
			}
		}
		if winners != 1 || losers != 1 {
			t.Fatalf("append outcomes %d winners %d losers, want 1 and 1", winners, losers)
		}
		if got := sessionVersion(t, db, "s1"); got != version+1 {
			t.Fatalf("session version %d, want %d after one append", got, version+1)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_message WHERE session_id = $1`, "s1"); got != int(version)+1 {
			t.Fatalf("session_message rows = %d, want %d", got, version+1)
		}
	})

	t.Run("row write requires barrier", func(t *testing.T) {
		db := newDB(t, bindSchema("rowbarrier"))
		rows := rowsPrincipalStore(t, db)
		if _, err := rows.Append(ctx, "s1", 0, historyMessage("one")); !errors.Is(err, postgres.ErrHistoryCutoverRequired) {
			t.Fatalf("append err = %v, want ErrHistoryCutoverRequired", err)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_record`); got != 0 {
			t.Fatalf("session_record rows = %d, want 0", got)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_message`); got != 0 {
			t.Fatalf("session_message rows = %d, want 0", got)
		}
	})

	t.Run("row read consistency", func(t *testing.T) {
		db := newDB(t, bindSchema("rowconsistent"))
		bridge := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		if _, err := bridge.Append(ctx, "s1", 0, historyMessage("one"), historyMessage("two")); err != nil {
			t.Fatal(err)
		}
		cutOver(t, ctx, db)
		if _, err := db.Pool().Exec(ctx,
			`DELETE FROM `+db.Schema()+`.session_message WHERE session_id = $1 AND ordinal = 1`, "s1"); err != nil {
			t.Fatal(err)
		}
		h, err := rowsReadStore(t, db).Load(ctx, "s1")
		if err == nil {
			t.Fatalf("Load with a missing row returned version %d len %d, want error", h.Version, len(h.Messages))
		}
	})

	t.Run("creation and empty append", func(t *testing.T) {
		db := newDB(t, bindSchema("rowcreate"))
		cutOver(t, ctx, db)
		rows := rowsPrincipalStore(t, db)
		version, err := rows.Append(ctx, "s1", 0, historyMessage("one"), historyMessage("two"))
		if err != nil {
			t.Fatal(err)
		}
		if version != 2 {
			t.Fatalf("creation version %d, want 2", version)
		}
		var history string
		if err := db.Pool().QueryRow(ctx,
			`SELECT history::text FROM `+db.Schema()+`.session_record WHERE session_id = $1`, "s1").Scan(&history); err != nil {
			t.Fatal(err)
		}
		if history != "[]" {
			t.Fatalf("creation history %s, want []", history)
		}
		got := messageRows(t, db, "s1")
		if len(got) != 2 || got[0].ordinal != 1 || got[1].ordinal != 2 {
			t.Fatalf("creation rows %v, want ordinals 1 and 2", got)
		}
		version, err = rows.Append(ctx, "s1", 2)
		if err != nil {
			t.Fatalf("empty append: %v", err)
		}
		if version != 2 {
			t.Fatalf("empty append version %d, want 2", version)
		}
		if got := sessionVersion(t, db, "s1"); got != 2 {
			t.Fatalf("stored version %d, want 2 after empty append", got)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_message WHERE session_id = $1`, "s1"); got != 2 {
			t.Fatalf("session_message rows = %d, want 2 after empty append", got)
		}
	})

	t.Run("compaction retry", func(t *testing.T) {
		db := newDB(t, bindSchema("rowcompact"))
		cutOver(t, ctx, db)
		rows := rowsPrincipalStore(t, db)
		version := seedSession(t, ctx, rows, "s1")
		message, _ := compactionPublicationMessage(t, "s1", "run-1", version, []types.Block{types.Text{Text: "summary"}})
		committed, err := rows.AppendCompaction(ctx, "s1", version, message)
		if err != nil {
			t.Fatal(err)
		}
		if committed != version+1 {
			t.Fatalf("compaction version %d, want %d", committed, version+1)
		}
		stale, err := rows.AppendCompaction(ctx, "s1", version, message)
		if err != nil {
			t.Fatalf("stale compaction retry: %v", err)
		}
		if stale != committed {
			t.Fatalf("stale retry version %d, want committed %d", stale, committed)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_message WHERE session_id = $1`, "s1"); got != int(committed) {
			t.Fatalf("session_message rows = %d, want %d", got, committed)
		}
		if got := sessionVersion(t, db, "s1"); got != committed {
			t.Fatalf("stored version %d, want %d", got, committed)
		}
	})

	t.Run("fork prefix", func(t *testing.T) {
		db := newDB(t, bindSchema("rowfork"))
		bridge := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		if _, err := bridge.Append(ctx, "p1", 0, historyMessage("one"), historyMessage("two")); err != nil {
			t.Fatal(err)
		}
		parent, err := bridge.Load(ctx, "p1")
		if err != nil {
			t.Fatal(err)
		}
		if parent.ForkedFrom != nil {
			t.Fatalf("parent fork point %v, want nil", parent.ForkedFrom)
		}
		if _, err := bridge.Append(ctx, "p1-fork", 0, historyMessage("fork-one")); err != nil {
			t.Fatal(err)
		}
		forkPoint := `{"SessionID":"p1","UpTo":"` + parent.Messages[1].ID + `"}`
		if _, err := db.Pool().Exec(ctx,
			`UPDATE `+db.Schema()+`.session_record SET kind = $1, forked_from = $2::jsonb WHERE session_id = $3`,
			stores.SessionFork, forkPoint, "p1-fork"); err != nil {
			t.Fatal(err)
		}
		cutOver(t, ctx, db)

		h, err := rowsReadStore(t, db).Load(ctx, "p1-fork")
		if err != nil {
			t.Fatal(err)
		}
		if h.ForkedFrom == nil || h.ForkedFrom.SessionID != "p1" || h.ForkedFrom.UpTo != parent.Messages[1].ID {
			t.Fatalf("fork point %+v, want p1 up to %s", h.ForkedFrom, parent.Messages[1].ID)
		}
		if h.Version != 1 || len(h.Messages) != 1 {
			t.Fatalf("fork history version %d len %d, want 1 len 1", h.Version, len(h.Messages))
		}
		if got := blockText(t, h.Messages[0]); got != "fork-one" {
			t.Fatalf("fork message %q, want fork-one", got)
		}
	})

	t.Run("row stores no longer read legacy history", func(t *testing.T) {
		db := newDB(t, bindSchema("rownohistory"))
		bridge := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		version, err := bridge.Append(ctx, "s1", 0, historyMessage("one"), historyMessage("two"))
		if err != nil {
			t.Fatal(err)
		}
		if version != 2 {
			t.Fatalf("seed version %d, want 2", version)
		}
		cutOver(t, ctx, db)
		if _, err := db.Pool().Exec(ctx,
			`ALTER TABLE `+histQuote(db.Schema())+`.session_record DROP COLUMN history`); err != nil {
			t.Fatalf("drop legacy column: %v", err)
		}

		rows := rowsPrincipalStore(t, db)
		version, err = rows.Append(ctx, "s1", 2, historyMessage("three"))
		if err != nil {
			t.Fatalf("row append: %v", err)
		}
		if version != 3 {
			t.Fatalf("row append version %d, want 3", version)
		}

		message, payload := compactionPublicationMessage(t, "s1", "run-1", 3, []types.Block{types.Text{Text: "summary"}})
		committed, err := rows.AppendCompaction(ctx, "s1", 3, message)
		if err != nil {
			t.Fatal(err)
		}
		if committed != 4 {
			t.Fatalf("compaction version %d, want 4", committed)
		}
		stale, err := rows.AppendCompaction(ctx, "s1", 3, message)
		if err != nil {
			t.Fatalf("stale compaction retry: %v", err)
		}
		if stale != 4 {
			t.Fatalf("stale retry version %d, want 4", stale)
		}

		h, err := rowsReadStore(t, db).Load(ctx, "s1")
		if err != nil {
			t.Fatal(err)
		}
		if h.Version != 4 || len(h.Messages) != 4 {
			t.Fatalf("loaded version %d len %d, want 4 len 4", h.Version, len(h.Messages))
		}
		if got := blockText(t, h.Messages[2]); got != "three" {
			t.Fatalf("message 2 %q, want three", got)
		}
		if h.Messages[3].ID != payload.PublicationID {
			t.Fatalf("message 3 id %s, want publication %s", h.Messages[3].ID, payload.PublicationID)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_message WHERE session_id = $1`, "s1"); got != 4 {
			t.Fatalf("session_message rows = %d, want 4", got)
		}
	})
}
