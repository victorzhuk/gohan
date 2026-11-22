//go:build full

package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// retireMapFS composes the real embedded-eligible migrations with the
// staged retirement migration, as migrateFS would see it after the retire
// file is accepted into migrations/.
func retireMapFS(t *testing.T) fstest.MapFS {
	t.Helper()
	entries, err := os.ReadDir("migrations")
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	out := fstest.MapFS{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, rerr := os.ReadFile(filepath.Join("migrations", e.Name()))
		if rerr != nil {
			t.Fatalf("read %s: %v", e.Name(), rerr)
		}
		out["migrations/"+e.Name()] = &fstest.MapFile{Data: data}
	}
	staged, err := os.ReadFile(filepath.Join("migrations-retire", "00011_session_history_retire.sql"))
	if err != nil {
		t.Fatalf("read staged retire migration: %v", err)
	}
	out["migrations/00011_session_history_retire.sql"] = &fstest.MapFile{Data: staged}
	return out
}

func sessionRecordColumns(t *testing.T, pool *pgxpool.Pool, schema string) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`SELECT column_name FROM information_schema.columns
		 WHERE table_schema = $1 AND table_name = 'session_record'
		 ORDER BY ordinal_position`, schema)
	if err != nil {
		t.Fatalf("read session_record columns: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan column name: %v", err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read session_record columns: %v", err)
	}
	return out
}

func seedHistorySession(t *testing.T, pool *pgxpool.Pool, schema, sessionID string, ids ...string) {
	t.Helper()
	envelopes := make([]stores.RecordEnvelope, 0, len(ids))
	for _, id := range ids {
		raw, err := json.Marshal(types.Message{ID: id, Role: types.RoleUser})
		if err != nil {
			t.Fatalf("marshal message: %v", err)
		}
		envelopes = append(envelopes, stores.RecordEnvelope{Shape: "Message", SchemaVersion: int(stores.CurrentSchemaVersion), Payload: raw})
	}
	history, err := json.Marshal(envelopes)
	if err != nil {
		t.Fatalf("marshal history: %v", err)
	}
	payload, err := encodeRecord("SessionMeta", sessionMetaRecord{CreatedAt: time.Unix(0, 0).UTC(), LastActivity: time.Unix(0, 0).UTC(), Messages: len(ids)})
	if err != nil {
		t.Fatalf("encode session meta: %v", err)
	}
	_, err = pool.Exec(context.Background(),
		`INSERT INTO `+quoteIdent(schema)+`.session_record (session_id, owner, kind, archived, version, history, payload)
		 VALUES ($1, $2::jsonb, 0, false, $3, $4::jsonb, $5)`,
		sessionID, `{"Tenant":"t1","Subject":"u1"}`, int64(len(ids)), string(history), payload)
	if err != nil {
		t.Fatalf("seed session %s: %v", sessionID, err)
	}
}

func TestHistoryRetirement(t *testing.T) {
	ctx := context.Background()

	t.Run("stores.pg-history-retirement-barrier", func(t *testing.T) {
		// A declared floor of 10 carries version 11 to the contract gate,
		// and a refusal leaves the legacy column in place.
		schema := fmt.Sprintf("retire_block_%d", time.Now().UnixNano())
		pool := poolFor(t, schema)
		if _, err := migrateFS(ctx, pool, retireMapFS(t), MigrateOptions{Schema: schema, MinReaderVersion: 10, TargetVersion: 10}); err != nil {
			t.Fatalf("migrate to 10 with floor 10: %v", err)
		}
		_, err := migrateFS(ctx, pool, retireMapFS(t), MigrateOptions{Schema: schema, MinReaderVersion: 10})
		if !errors.Is(err, ErrContractMigrationBlocked) {
			t.Fatalf("migrate 11 with floor 10 = %v, want ErrContractMigrationBlocked", err)
		}
		if !slices.Contains(sessionRecordColumns(t, pool, schema), "history") {
			t.Fatalf("history column dropped despite the refusal")
		}

		// An adequate reader declaration is not fleet proof: without the
		// operator's confirmation the cutover refuses and writes nothing.
		schema = fmt.Sprintf("retire_cut_%d", time.Now().UnixNano())
		pool = poolFor(t, schema)
		if _, err := migrateFS(ctx, pool, retireMapFS(t), MigrateOptions{Schema: schema, TargetVersion: 10, MinReaderVersion: 11}); err != nil {
			t.Fatalf("migrate to 10 with floor 11: %v", err)
		}
		if !slices.Contains(sessionRecordColumns(t, pool, schema), "history") {
			t.Fatalf("history column absent at version 10, seed would fail")
		}
		seedHistorySession(t, pool, schema, "cut1", "m1", "m2")
		if _, err := BackfillHistory(ctx, pool, HistoryBackfillOptions{Schema: schema}); err != nil {
			t.Fatalf("backfill: %v", err)
		}
		if _, err := CutoverHistory(ctx, pool, HistoryCutoverOptions{Schema: schema}); err == nil {
			t.Fatalf("CutoverHistory without ConfirmLegacyStopped accepted")
		} else if !strings.Contains(err.Error(), "legacy fleet") {
			t.Fatalf("cutover refusal %q, want the legacy-fleet proof demand", err)
		}
		if _, ok, err := ReadHistoryBarrier(ctx, pool, schema); ok || err != nil {
			t.Fatalf("barrier present after refused cutover: ok=%v err=%v", ok, err)
		}

		first, err := CutoverHistory(ctx, pool, HistoryCutoverOptions{Schema: schema, ConfirmLegacyStopped: true})
		if err != nil {
			t.Fatalf("confirmed cutover: %v", err)
		}
		second, err := CutoverHistory(ctx, pool, HistoryCutoverOptions{Schema: schema, ConfirmLegacyStopped: true})
		if err != nil {
			t.Fatalf("second cutover: %v", err)
		}
		if !first.CutoverAt.Equal(second.CutoverAt) || first.RowsVerified != second.RowsVerified || first.SessionsVerified != second.SessionsVerified {
			t.Fatalf("second cutover overwrote the barrier: %+v then %+v", first, second)
		}
		if first.RowsVerified != 2 || first.SessionsVerified != 1 {
			t.Fatalf("barrier %+v, want 2 verified rows across 1 session", first)
		}
	})

	t.Run("retire_fresh_to_11_drops_history", func(t *testing.T) {
		schema := fmt.Sprintf("retire_fresh_%d", time.Now().UnixNano())
		pool := poolFor(t, schema)
		if _, err := migrateFS(ctx, pool, retireMapFS(t), MigrateOptions{Schema: schema, MinReaderVersion: 11}); err != nil {
			t.Fatalf("fresh migrate with floor 11: %v", err)
		}
		if slices.Contains(sessionRecordColumns(t, pool, schema), "history") {
			t.Fatalf("fresh-to-11 still carries the history column")
		}
	})

	t.Run("retire_upgraded_matches_fresh", func(t *testing.T) {
		head := srcHeadVersion(retireMapFS(t))
		upgraded := fmt.Sprintf("retire_up_%d", time.Now().UnixNano())
		pool := poolFor(t, upgraded)
		if _, err := migrateFS(ctx, pool, retireMapFS(t), MigrateOptions{Schema: upgraded, MinReaderVersion: 10, TargetVersion: head - 1}); err != nil {
			t.Fatalf("migrate to %d with floor 10: %v", head-1, err)
		}
		if _, err := migrateFS(ctx, pool, retireMapFS(t), MigrateOptions{Schema: upgraded, MinReaderVersion: 11}); err != nil {
			t.Fatalf("upgrade to %d: %v", head, err)
		}

		fresh := fmt.Sprintf("retire_up_fresh_%d", time.Now().UnixNano())
		fpool := poolFor(t, fresh)
		if _, err := migrateFS(ctx, pool, retireMapFS(t), MigrateOptions{Schema: fresh, MinReaderVersion: 11}); err != nil {
			t.Fatalf("fresh migrate with floor 11: %v", err)
		}
		gotUp := sessionRecordColumns(t, pool, upgraded)
		gotFresh := sessionRecordColumns(t, fpool, fresh)
		if !slices.Equal(gotUp, gotFresh) {
			t.Fatalf("upgraded columns %v != fresh columns %v", gotUp, gotFresh)
		}
		if slices.Contains(gotUp, "history") {
			t.Fatalf("upgraded schema still carries the history column")
		}
	})

	t.Run("retire_down_restores_history", func(t *testing.T) {
		schema := fmt.Sprintf("retire_down_%d", time.Now().UnixNano())
		pool := poolFor(t, schema)
		if _, err := migrateFS(ctx, pool, retireMapFS(t), MigrateOptions{Schema: schema, MinReaderVersion: 11}); err != nil {
			t.Fatalf("fresh migrate with floor 11: %v", err)
		}
		staged, err := os.ReadFile(filepath.Join("migrations-retire", "00011_session_history_retire.sql"))
		if err != nil {
			t.Fatalf("read staged retire migration: %v", err)
		}
		_, down, found := strings.Cut(string(staged), "-- +goose Down")
		if !found {
			t.Fatalf("staged retire migration has no Down section")
		}
		down = strings.Replace(down, "ALTER TABLE session_record", "ALTER TABLE "+quoteIdent(schema)+".session_record", 1)
		if _, err := pool.Exec(ctx, down); err != nil {
			t.Fatalf("apply Down section: %v", err)
		}
		if !slices.Contains(sessionRecordColumns(t, pool, schema), "history") {
			t.Fatalf("Down section did not restore the history column")
		}
		var def string
		if err := pool.QueryRow(ctx,
			`SELECT column_default FROM information_schema.columns
			 WHERE table_schema = $1 AND table_name = 'session_record' AND column_name = 'history'`,
			schema).Scan(&def); err != nil {
			t.Fatalf("read restored default: %v", err)
		}
		if !strings.Contains(def, "'[]'") {
			t.Fatalf("restored history default %q, want '[]'", def)
		}
	})
}
