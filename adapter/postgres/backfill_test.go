//go:build full

package postgres_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/adapter/postgres/internal/historycmd"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func histMsg(n int) types.Message {
	return types.Message{Role: types.RoleUser, Meta: map[string]any{"text": fmt.Sprintf("m%d", n)}}
}

func histSessionLog(t *testing.T, db *postgres.DB) *postgres.SessionLog {
	t.Helper()
	return postgres.NewSessionLog(db, postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)))
}

func histAppend(t *testing.T, ctx context.Context, log *postgres.SessionLog, sessionID string, expected int64, n int) int64 {
	t.Helper()
	for i := range n {
		v, err := log.Append(ctx, sessionID, expected, histMsg(int(expected)+i+1))
		if err != nil {
			t.Fatalf("append session %s at version %d: %v", sessionID, expected, err)
		}
		expected = v
	}
	return expected
}

func histQuote(schema string) string {
	return pgx.Identifier{schema}.Sanitize()
}

func TestHistoryBackfill(t *testing.T) {
	ctx := context.Background()

	t.Run("stores.pg-history-backfill-resume", func(t *testing.T) {
		schema := bindSchema("histbackfill")
		db := newDB(t, schema)
		pool := db.Pool()
		log := histSessionLog(t, db)

		histAppend(t, ctx, log, "s1", 0, 3)
		histAppend(t, ctx, log, "s2", 0, 2)

		part, err := postgres.BackfillHistory(ctx, pool, postgres.HistoryBackfillOptions{Schema: schema, Batch: 2, MaxBatches: 1})
		if err != nil {
			t.Fatalf("partial backfill: %v", err)
		}
		if part.Batches != 1 || part.Completed != 0 || part.Pending != 1 {
			t.Fatalf("partial backfill report %+v, want one committed step and no completion", part)
		}

		if _, err := log.Append(ctx, "s1", 3, histMsg(4)); err != nil {
			t.Fatalf("bridge append while suspended: %v", err)
		}

		done, err := postgres.BackfillHistory(ctx, pool, postgres.HistoryBackfillOptions{Schema: schema, Batch: 2})
		if err != nil {
			t.Fatalf("resume backfill: %v", err)
		}
		if done.Completed != 2 || done.Pending != 0 {
			t.Fatalf("resume report %+v, want both sessions completed", done)
		}

		rec, err := postgres.ReconcileHistory(ctx, pool, postgres.HistoryReconcileOptions{Schema: schema})
		if err != nil {
			t.Fatalf("reconcile: %v (mismatches %+v)", err, rec.Mismatches)
		}
		if rec.Sessions != 2 || rec.Rows != 6 || len(rec.Mismatches) != 0 {
			t.Fatalf("reconcile report %+v, want 2 sessions, 6 rows, no mismatches", rec)
		}

		// A row whose envelope diverges from the legacy history document
		// must surface as a mismatch, not pass silently.
		if _, err := pool.Exec(ctx,
			`UPDATE `+histQuote(schema)+`.session_message SET envelope = jsonb_set(envelope, '{payload,ID}', '"tampered"')
			 WHERE session_id = $1 AND ordinal = 2`, "s2"); err != nil {
			t.Fatalf("inject divergent envelope: %v", err)
		}
		badEnv, envErr := postgres.ReconcileHistory(ctx, pool, postgres.HistoryReconcileOptions{Schema: schema})
		if envErr == nil {
			t.Fatalf("reconcile accepted a divergent envelope: %+v", badEnv)
		}
		foundS2 := false
		for _, m := range badEnv.Mismatches {
			if m.SessionID == "s2" {
				foundS2 = true
			}
		}
		if !foundS2 {
			t.Fatalf("mismatches %+v, want one for session s2", badEnv.Mismatches)
		}

		// Restoring the stored envelope from the legacy history document
		// at the row's ordinal must make reconcile clean again.
		if _, err := pool.Exec(ctx,
			`UPDATE `+histQuote(schema)+`.session_message m SET envelope = r.history -> (m.ordinal - 1)::int
			 FROM `+histQuote(schema)+`.session_record r
			 WHERE r.session_id = m.session_id AND m.session_id = $1 AND m.ordinal = 2`, "s2"); err != nil {
			t.Fatalf("restore envelope: %v", err)
		}
		clean, cerr := postgres.ReconcileHistory(ctx, pool, postgres.HistoryReconcileOptions{Schema: schema})
		if cerr != nil {
			t.Fatalf("reconcile after restore: %v (mismatches %+v)", cerr, clean.Mismatches)
		}
		if len(clean.Mismatches) != 0 {
			t.Fatalf("mismatches %+v, want none after restore", clean.Mismatches)
		}

		if _, err := pool.Exec(ctx,
			`DELETE FROM `+histQuote(schema)+`.session_message WHERE session_id = $1 AND ordinal = 2`, "s1"); err != nil {
			t.Fatalf("inject gap: %v", err)
		}
		bad, rerr := postgres.ReconcileHistory(ctx, pool, postgres.HistoryReconcileOptions{Schema: schema})
		if rerr == nil {
			t.Fatalf("reconcile accepted a deleted row: %+v", bad)
		}
		found := false
		for _, m := range bad.Mismatches {
			if m.SessionID == "s1" {
				found = true
			}
		}
		if !found {
			t.Fatalf("mismatches %+v, want one for session s1", bad.Mismatches)
		}

		if _, err := postgres.CutoverHistory(ctx, pool, postgres.HistoryCutoverOptions{Schema: schema, ConfirmLegacyStopped: true}); err == nil {
			t.Fatalf("cutover accepted a broken history")
		}
		if _, ok, err := postgres.ReadHistoryBarrier(ctx, pool, schema); ok || err != nil {
			t.Fatalf("barrier present after refused cutover: ok=%v err=%v", ok, err)
		}
	})

	t.Run("max_batches_budget_is_whole_run", func(t *testing.T) {
		schema := bindSchema("histbudget")
		db := newDB(t, schema)
		pool := db.Pool()
		log := histSessionLog(t, db)

		// Each session needs two committed steps: the phase-0 flip and the
		// completing copy. MaxBatches 1 must therefore spend every run on
		// the session the enumeration reaches first.
		histAppend(t, ctx, log, "a1", 0, 2)
		histAppend(t, ctx, log, "b2", 0, 2)

		opts := postgres.HistoryBackfillOptions{Schema: schema, Batch: 2, MaxBatches: 1}
		histProgressPhase := func(t *testing.T, sessionID string) (int16, bool) {
			t.Helper()
			var phase int16
			err := pool.QueryRow(ctx,
				`SELECT phase FROM `+histQuote(schema)+`.session_message_backfill WHERE session_id = $1`, sessionID).Scan(&phase)
			if errors.Is(err, pgx.ErrNoRows) {
				return 0, false
			}
			if err != nil {
				t.Fatalf("read progress of %s: %v", sessionID, err)
			}
			return phase, true
		}

		// Every capped run commits at most one step, and the enumeration
		// keeps the budget on the first session until that session is done
		// (bridge-written rows may add delete steps before the flip).
		for i := range 16 {
			r, err := postgres.BackfillHistory(ctx, pool, opts)
			if err != nil {
				t.Fatalf("capped run %d: %v", i+1, err)
			}
			if r.Batches != 1 || r.Sessions != 1 {
				t.Fatalf("capped run %d report %+v, want exactly one committed step on one session", i+1, r)
			}
			if _, ok := histProgressPhase(t, "b2"); ok {
				break
			}
		}

		// The budget reached the second session only after the first was
		// verified complete.
		phaseB, ok := histProgressPhase(t, "b2")
		if !ok || phaseB == 2 {
			t.Fatalf("second session progress row phase %d present %v, want it advanced below phase 2", phaseB, ok)
		}
		phaseA, ok := histProgressPhase(t, "a1")
		if !ok || phaseA != 2 {
			t.Fatalf("first session progress row phase %d present %v, want 2", phaseA, ok)
		}

		done, err := postgres.BackfillHistory(ctx, pool, postgres.HistoryBackfillOptions{Schema: schema, Batch: 2})
		if err != nil {
			t.Fatalf("final run: %v", err)
		}
		if done.Completed != 1 || done.Pending != 0 {
			t.Fatalf("final run report %+v, want the second session completed", done)
		}
		rec, err := postgres.ReconcileHistory(ctx, pool, postgres.HistoryReconcileOptions{Schema: schema})
		if err != nil {
			t.Fatalf("reconcile: %v (mismatches %+v)", err, rec.Mismatches)
		}
	})

	t.Run("empty_history_completes_explicitly", func(t *testing.T) {
		schema := bindSchema("histempty")
		db := newDB(t, schema)
		log := histSessionLog(t, db)

		if _, err := log.Append(ctx, "e1", 0); err != nil {
			t.Fatalf("create empty session: %v", err)
		}
		rep, err := postgres.BackfillHistory(ctx, db.Pool(), postgres.HistoryBackfillOptions{Schema: schema})
		if err != nil {
			t.Fatalf("backfill empty session: %v", err)
		}
		if rep.Completed != 1 || rep.Pending != 0 {
			t.Fatalf("empty session report %+v, want completed", rep)
		}
		var phase int16
		if err := db.Pool().QueryRow(ctx,
			`SELECT phase FROM `+histQuote(schema)+`.session_message_backfill WHERE session_id = $1`, "e1").Scan(&phase); err != nil {
			t.Fatalf("read progress: %v", err)
		}
		if phase != 2 {
			t.Fatalf("empty session phase %d, want 2", phase)
		}
	})
}

func TestHistoryRollback(t *testing.T) {
	ctx := context.Background()
	t.Run("stores.pg-history-rollback", func(t *testing.T) {
		schema := bindSchema("histrollback")
		db := newDB(t, schema)
		pool := db.Pool()
		log := histSessionLog(t, db)

		v := histAppend(t, ctx, log, "r1", 0, 2)
		if v != 2 {
			t.Fatalf("append version %d, want 2", v)
		}
		if _, err := postgres.BackfillHistory(ctx, pool, postgres.HistoryBackfillOptions{Schema: schema}); err != nil {
			t.Fatalf("backfill: %v", err)
		}

		raw, err := json.Marshal(types.Message{ID: "mrow", Role: types.RoleAssistant})
		if err != nil {
			t.Fatalf("marshal row-only message: %v", err)
		}
		env, err := json.Marshal(stores.RecordEnvelope{Shape: "Message", SchemaVersion: int(stores.CurrentSchemaVersion), Payload: raw})
		if err != nil {
			t.Fatalf("marshal row-only envelope: %v", err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO `+histQuote(schema)+`.session_message (session_id, ordinal, message_id, envelope)
			 VALUES ($1, 3, 'mrow', $2::jsonb)`, "r1", string(env)); err != nil {
			t.Fatalf("row-only insert: %v", err)
		}
		if _, err := pool.Exec(ctx,
			`UPDATE `+histQuote(schema)+`.session_record SET version = version + 1 WHERE session_id = $1`, "r1"); err != nil {
			t.Fatalf("row-only version bump: %v", err)
		}

		pre, err := log.Load(ctx, "r1")
		if err != nil {
			t.Fatalf("legacy load before reconstruct: %v", err)
		}
		if pre.Version != 3 || len(pre.Messages) != 2 {
			t.Fatalf("legacy load read version %d with %d messages, want version 3 with 2 messages: reconstruction is the downgrade prerequisite", pre.Version, len(pre.Messages))
		}

		rep, err := postgres.ReconstructLegacyHistory(ctx, pool, postgres.HistoryReconstructOptions{Schema: schema, SessionID: "r1", Verify: true})
		if err != nil {
			t.Fatalf("reconstruct: %v", err)
		}
		if rep.Sessions != 1 || rep.Rows != 3 {
			t.Fatalf("reconstruct report %+v, want 1 session, 3 rows", rep)
		}

		post, err := log.Load(ctx, "r1")
		if err != nil {
			t.Fatalf("load after reconstruct: %v", err)
		}
		if post.Version != 3 || len(post.Messages) != 3 || post.Messages[2].ID != "mrow" {
			t.Fatalf("reconstructed load: version %d, %d messages, last %q; want version 3, 3 messages ending mrow", post.Version, len(post.Messages), post.Messages[len(post.Messages)-1].ID)
		}
		if post.Messages[0].ID != pre.Messages[0].ID || post.Messages[1].ID != pre.Messages[1].ID {
			t.Fatalf("reconstruction reordered the original messages")
		}
	})
}

func TestHistoryCommand(t *testing.T) {
	ctx := context.Background()
	schema := bindSchema("histcmd")
	db := newDB(t, schema)
	log := histSessionLog(t, db)
	histAppend(t, ctx, log, "c1", 0, 2)

	args := func(extra ...string) []string {
		return append([]string{"-dsn", dsn(t), "-schema", schema}, extra...)
	}

	var out, errBuf bytes.Buffer
	if err := historycmd.RunBackfill(ctx, args(), &out, &errBuf); err != nil {
		t.Fatalf("RunBackfill: %v (stderr: %s)", err, errBuf.String())
	}
	var bf struct {
		Sessions  int   `json:"sessions"`
		Rows      int64 `json:"rows"`
		Completed int   `json:"completed"`
		Pending   int   `json:"pending"`
		Batches   int   `json:"batches"`
	}
	if err := json.Unmarshal(out.Bytes(), &bf); err != nil {
		t.Fatalf("backfill JSON %q: %v", out.String(), err)
	}
	if bf.Completed != 1 || bf.Pending != 0 || bf.Rows != 2 {
		t.Fatalf("backfill report %+v, want one completed session with 2 rows", bf)
	}

	out.Reset()
	if err := historycmd.RunReconcile(ctx, args(), &out, &errBuf); err != nil {
		t.Fatalf("RunReconcile: %v (stderr: %s)", err, errBuf.String())
	}
	var rec struct {
		Sessions   int   `json:"sessions"`
		Rows       int64 `json:"rows"`
		Mismatches []struct {
			SessionID string `json:"session_id"`
			Detail    string `json:"detail"`
		} `json:"mismatches"`
	}
	if err := json.Unmarshal(out.Bytes(), &rec); err != nil {
		t.Fatalf("reconcile JSON %q: %v", out.String(), err)
	}
	if rec.Sessions != 1 || rec.Rows != 2 || len(rec.Mismatches) != 0 {
		t.Fatalf("reconcile report %+v, want clean 1 session 2 rows", rec)
	}

	out.Reset()
	errBuf.Reset()
	if err := historycmd.RunCutover(ctx, args(), &out, &errBuf); err == nil {
		t.Fatalf("RunCutover without -confirm-legacy-stopped accepted")
	}

	out.Reset()
	errBuf.Reset()
	if err := historycmd.RunCutover(ctx, args("-confirm-legacy-stopped=true"), &out, &errBuf); err != nil {
		t.Fatalf("RunCutover: %v (stderr: %s)", err, errBuf.String())
	}
	var bar struct {
		CutoverAt        time.Time `json:"cutover_at"`
		RowsVerified     int64     `json:"rows_verified"`
		SessionsVerified int64     `json:"sessions_verified"`
	}
	if err := json.Unmarshal(out.Bytes(), &bar); err != nil {
		t.Fatalf("cutover JSON %q: %v", out.String(), err)
	}
	if bar.RowsVerified != 2 || bar.SessionsVerified != 1 || bar.CutoverAt.IsZero() {
		t.Fatalf("cutover barrier %+v, want 2 rows 1 session with an instant", bar)
	}

	out.Reset()
	errBuf.Reset()
	if err := historycmd.RunReconstruct(ctx, args("-verify=true"), &out, &errBuf); err != nil {
		t.Fatalf("RunReconstruct: %v (stderr: %s)", err, errBuf.String())
	}
	var rc struct {
		Sessions int   `json:"sessions"`
		Rows     int64 `json:"rows"`
	}
	if err := json.Unmarshal(out.Bytes(), &rc); err != nil {
		t.Fatalf("reconstruct JSON %q: %v", out.String(), err)
	}
	if rc.Sessions != 1 || rc.Rows != 2 {
		t.Fatalf("reconstruct report %+v, want 1 session 2 rows", rc)
	}
}
