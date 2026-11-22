//go:build full

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/adapter/postgres"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func historyMessage(text string) types.Message {
	return types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: text}}}
}

func blockText(t *testing.T, m types.Message) string {
	t.Helper()
	tb, ok := m.Blocks[0].(types.Text)
	if !ok {
		t.Fatalf("message %s block %#v, want types.Text", m.ID, m.Blocks[0])
	}
	return tb.Text
}

type historyRow struct {
	ordinal   int64
	messageID string
}

func messageRows(t *testing.T, db *postgres.DB, sessionID string) []historyRow {
	t.Helper()
	rows, err := db.Pool().Query(context.Background(),
		`SELECT ordinal, message_id FROM `+db.Schema()+`.session_message WHERE session_id = $1 ORDER BY ordinal`, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []historyRow
	for rows.Next() {
		var r historyRow
		if err := rows.Scan(&r.ordinal, &r.messageID); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSessionHistory(t *testing.T) {
	ctx := context.Background()

	t.Run("stores.pg-history-bridge-skew", func(t *testing.T) {
		db := newDB(t, bindSchema("histskew"))
		s := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		seedSession(t, ctx, s, "s1")
		// The seed ran through the bridge; strip its mirror rows to
		// reproduce the pre-bridge shape the legacy writer left behind.
		if _, err := db.Pool().Exec(ctx, `DELETE FROM `+db.Schema()+`.session_message WHERE session_id = $1`, "s1"); err != nil {
			t.Fatal(err)
		}

		// A legacy writer holds the same session row lock, concatenates
		// one envelope and bumps the version, leaving no bridge rows.
		raw, err := json.Marshal(types.Message{ID: "m-skew", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "skew"}}})
		if err != nil {
			t.Fatal(err)
		}
		envelope, err := json.Marshal(stores.RecordEnvelope{Shape: "Message", SchemaVersion: int(stores.CurrentSchemaVersion), Payload: raw})
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.Pool().Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		schema := db.Schema()
		if _, err := tx.Exec(ctx, `SELECT session_id FROM `+schema+`.session_record WHERE session_id = $1 FOR UPDATE`, "s1"); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(ctx, `UPDATE `+schema+`.session_record SET history = history || $2::jsonb, version = version + 1 WHERE session_id = $1`, "s1", envelope); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}

		h, err := s.Load(ctx, "s1")
		if err != nil {
			t.Fatal(err)
		}
		if h.Version != 2 || len(h.Messages) != 2 {
			t.Fatalf("skewed history version %d len %d, want 2 len 2", h.Version, len(h.Messages))
		}
		if got := blockText(t, h.Messages[0]); got != "seed" {
			t.Fatalf("first message %q, want seed", got)
		}
		if got := blockText(t, h.Messages[1]); got != "skew" {
			t.Fatalf("second message %q, want skew", got)
		}
		if _, ok, err := postgres.ReadHistoryBarrier(ctx, db.Pool(), schema); err != nil || ok {
			t.Fatalf("ReadHistoryBarrier = (ok %v, err %v), want absent", ok, err)
		}
		if got := count(t, db, `SELECT count(*) FROM `+schema+`.session_message`); got != 0 {
			t.Fatalf("session_message rows = %d, want 0 before the bridge", got)
		}
		if got := count(t, db, `SELECT count(*) FROM `+schema+`.session_message_backfill`); got != 0 {
			t.Fatalf("session_message_backfill rows = %d, want 0 before the bridge", got)
		}

		version, err := s.Append(ctx, "s1", h.Version, historyMessage("bridge"))
		if err != nil {
			t.Fatal(err)
		}
		if version != 3 {
			t.Fatalf("bridge append version %d, want 3", version)
		}
		after, err := s.Load(ctx, "s1")
		if err != nil {
			t.Fatal(err)
		}
		if after.Version != 3 || len(after.Messages) != 3 {
			t.Fatalf("after bridge append version %d len %d, want 3 len 3", after.Version, len(after.Messages))
		}
		if got := blockText(t, after.Messages[2]); got != "bridge" {
			t.Fatalf("third message %q, want bridge: appended history lost order", got)
		}
		rows := messageRows(t, db, "s1")
		if len(rows) != 1 || rows[0].ordinal != 3 || rows[0].messageID != after.Messages[2].ID {
			t.Fatalf("bridge rows %v, want one row at ordinal 3 with id %s", rows, after.Messages[2].ID)
		}
		if _, ok, err := postgres.ReadHistoryBarrier(ctx, db.Pool(), schema); err != nil || ok {
			t.Fatalf("ReadHistoryBarrier after append = (ok %v, err %v), want absent", ok, err)
		}
	})

	t.Run("creation", func(t *testing.T) {
		db := newDB(t, bindSchema("histcreate"))
		s := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		version, err := s.Append(ctx, "s1", 0, historyMessage("one"), historyMessage("two"))
		if err != nil {
			t.Fatal(err)
		}
		if version != 2 {
			t.Fatalf("creation version %d, want 2", version)
		}
		h, err := s.Load(ctx, "s1")
		if err != nil {
			t.Fatal(err)
		}
		if h.Version != 2 || len(h.Messages) != 2 {
			t.Fatalf("loaded version %d len %d, want 2 len 2", h.Version, len(h.Messages))
		}
		rows := messageRows(t, db, "s1")
		if len(rows) != 2 || rows[0].ordinal != 1 || rows[1].ordinal != 2 {
			t.Fatalf("creation rows %v, want ordinals 1 and 2", rows)
		}
		if rows[0].messageID != h.Messages[0].ID || rows[1].messageID != h.Messages[1].ID {
			t.Fatalf("row ids (%s, %s), want load ids (%s, %s)", rows[0].messageID, rows[1].messageID, h.Messages[0].ID, h.Messages[1].ID)
		}
	})

	t.Run("multi and empty append", func(t *testing.T) {
		db := newDB(t, bindSchema("histmulti"))
		s := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		if _, err := s.Append(ctx, "s1", 0, historyMessage("one")); err != nil {
			t.Fatal(err)
		}
		version, err := s.Append(ctx, "s1", 1, historyMessage("two"), historyMessage("three"), historyMessage("four"))
		if err != nil {
			t.Fatal(err)
		}
		if version != 4 {
			t.Fatalf("multi append version %d, want 4", version)
		}
		rows := messageRows(t, db, "s1")
		if len(rows) != 4 || rows[3].ordinal != 4 {
			t.Fatalf("multi rows %v, want ordinals 1..4", rows)
		}
		empty, err := s.Append(ctx, "s1", version)
		if err != nil {
			t.Fatal(err)
		}
		if empty != version {
			t.Fatalf("empty append version %d, want %d", empty, version)
		}
		if got := messageRows(t, db, "s1"); len(got) != len(rows) {
			t.Fatalf("rows after empty append = %d, want %d", len(got), len(rows))
		}
		after, err := s.Load(ctx, "s1")
		if err != nil {
			t.Fatal(err)
		}
		if after.Version != version || len(after.Messages) != int(version) {
			t.Fatalf("after empty append version %d len %d, want %d", after.Version, len(after.Messages), version)
		}
	})

	t.Run("compaction retry", func(t *testing.T) {
		db := newDB(t, bindSchema("histcmp"))
		s := newCompactionSessionLog(t, db)
		version := seedSession(t, ctx, s, "s1")
		message, payload := compactionPublicationMessage(t, "s1", "run-1", version, []types.Block{types.Text{Text: "summary"}})
		committed, err := s.AppendCompaction(ctx, "s1", version, message)
		if err != nil {
			t.Fatal(err)
		}
		if committed != version+1 {
			t.Fatalf("compaction append version %d, want %d", committed, version+1)
		}
		rows := messageRows(t, db, "s1")
		if len(rows) != 2 || rows[1].ordinal != committed || rows[1].messageID != payload.PublicationID {
			t.Fatalf("compaction rows %v, want one row at ordinal %d with id %s", rows, committed, payload.PublicationID)
		}
		retry, err := s.AppendCompaction(ctx, "s1", version, message)
		if err != nil {
			t.Fatal(err)
		}
		if retry != committed {
			t.Fatalf("stale retry version %d, want committed %d", retry, committed)
		}
		if got := messageRows(t, db, "s1"); len(got) != len(rows) {
			t.Fatalf("rows after retry = %d, want %d", len(got), len(rows))
		}
	})

	t.Run("deletion cascade", func(t *testing.T) {
		db := newDB(t, bindSchema("histdel"))
		s := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		seedSession(t, ctx, s, "s1")
		if _, err := db.Pool().Exec(ctx, `INSERT INTO `+db.Schema()+`.session_message_backfill (session_id) VALUES ($1)`, "s1"); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(ctx, "s1"); err != nil {
			t.Fatal(err)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_record WHERE session_id = $1`, "s1"); got != 0 {
			t.Fatalf("session_record rows = %d, want 0 after delete", got)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_message WHERE session_id = $1`, "s1"); got != 0 {
			t.Fatalf("session_message rows = %d, want 0 after delete cascade", got)
		}
		if got := count(t, db, `SELECT count(*) FROM `+db.Schema()+`.session_message_backfill WHERE session_id = $1`, "s1"); got != 0 {
			t.Fatalf("session_message_backfill rows = %d, want 0 after delete cascade", got)
		}
	})

	t.Run("fork refusal", func(t *testing.T) {
		db := newDB(t, bindSchema("histfork"))
		s := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
		if _, ok := any(s).(stores.SessionForker); ok {
			t.Fatal("postgres session log implements stores.SessionForker")
		}
		stack, err := gohan.Build(gohan.WithStores(stores.Stores{SessionLog: s}))
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if _, err := stack.ForkSession(types.WithPrincipal(ctx, bindPrincipal), "s1", "s1"); !errors.Is(err, types.ErrSessionIndexRequired) {
			t.Fatalf("ForkSession err = %v, want types.ErrSessionIndexRequired", err)
		}
	})
}
