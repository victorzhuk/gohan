//go:build full

package postgres_test

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func newRemediationSessions(t *testing.T, name string, clk *advClock, opts ...postgres.SessionLogOption) (*postgres.SessionLog, *postgres.DB) {
	t.Helper()
	dbOpts := []postgres.Option{}
	if clk != nil {
		dbOpts = append(dbOpts, postgres.WithClock(clk.Now))
	}
	db := newDB(t, bindSchema(name), dbOpts...)
	opts = append([]postgres.SessionLogOption{postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal))}, opts...)
	return postgres.NewSessionLog(db, opts...), db
}

func remediationAppend(t *testing.T, ctx context.Context, s *postgres.SessionLog, id string) {
	t.Helper()
	if _, err := s.Append(ctx, id, 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append session %s: %v", id, err)
	}
}

func remediationOwner() types.SessionOwner {
	return types.SessionOwner{Tenant: bindPrincipal.Tenant, Subject: bindPrincipal.Subject}
}

func invalidCursorPrefix(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "list sessions: invalid cursor")
}

func TestSessions(t *testing.T) {
	ctx := context.Background()

	t.Run("stores.pg-sessions-order-and-filters", func(t *testing.T) {
		s, db := newRemediationSessions(t, "sessorder", nil)
		remediationAppend(t, ctx, s, "so-old")
		remediationAppend(t, ctx, s, "so-new")
		remediationAppend(t, ctx, s, "so-arch")
		remediationAppend(t, ctx, s, "so-fork")
		remediationAppend(t, ctx, s, "so-child")
		remediationAppend(t, ctx, s, "so-shadow")
		if _, err := s.Append(ctx, "so-old", 1, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "bump"}}}); err != nil {
			t.Fatalf("bump oldest: %v", err)
		}
		if _, err := db.Pool().Exec(ctx, `UPDATE session_record SET archived = true WHERE session_id = 'so-arch'`); err != nil {
			t.Fatalf("archive: %v", err)
		}
		for id, kind := range map[string]stores.SessionKind{
			"so-fork":   stores.SessionFork,
			"so-child":  stores.SessionChild,
			"so-shadow": stores.SessionShadow,
		} {
			if _, err := db.Pool().Exec(ctx,
				`UPDATE session_record SET kind = $1, forked_from = '{"SessionID":"so-old"}'::jsonb WHERE session_id = $2`,
				int(kind), id); err != nil {
				t.Fatalf("set kind %s: %v", id, err)
			}
		}
		metas, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{})
		if err != nil {
			t.Fatalf("Sessions: %v", err)
		}
		if cursor != "" {
			t.Fatalf("default page returned a cursor with %d sessions", len(metas))
		}
		var got []string
		for _, m := range metas {
			got = append(got, m.ID)
		}
		if strings.Join(got, ",") != "so-old,so-fork,so-new" {
			t.Fatalf("default page = %v, want primaries and fork only, bumped oldest first", got)
		}
		arch := true
		am, _, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Archived: &arch})
		if err != nil {
			t.Fatalf("Sessions archived: %v", err)
		}
		if len(am) != 1 || am[0].ID != "so-arch" || !am[0].Archived {
			t.Fatalf("archived listing = %+v, want [so-arch]", am)
		}
		child := []stores.SessionKind{stores.SessionChild}
		cm, _, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Kinds: child})
		if err != nil {
			t.Fatalf("Sessions child: %v", err)
		}
		if len(cm) != 1 || cm[0].ID != "so-child" {
			t.Fatalf("child listing = %+v, want [so-child]", cm)
		}
		shadow := []stores.SessionKind{stores.SessionShadow}
		sm, _, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Kinds: shadow})
		if err != nil {
			t.Fatalf("Sessions shadow: %v", err)
		}
		if len(sm) != 1 || sm[0].ID != "so-shadow" {
			t.Fatalf("shadow listing = %+v, want [so-shadow]", sm)
		}
	})

	t.Run("stores.pg-sessions-cursor-stable", func(t *testing.T) {
		s, _ := newRemediationSessions(t, "sessstable", nil)
		remediationAppend(t, ctx, s, "ss-1")
		remediationAppend(t, ctx, s, "ss-2")
		remediationAppend(t, ctx, s, "ss-3")
		page1, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		if len(page1) != 1 || page1[0].ID != "ss-3" || cursor == "" {
			t.Fatalf("page 1 = %+v cursor %q, want [ss-3] with a cursor", page1, cursor)
		}
		// Activity changes between pages must not move the boundary.
		if _, err := s.Append(ctx, "ss-1", 1, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "bump"}}}); err != nil {
			t.Fatalf("bump ss-1: %v", err)
		}
		page2, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: cursor, Limit: 1})
		if err != nil {
			t.Fatalf("page 2: %v", err)
		}
		if len(page2) != 1 || page2[0].ID != "ss-2" || cursor == "" {
			t.Fatalf("page 2 = %+v cursor %q, want [ss-2] with a cursor", page2, cursor)
		}
		page3, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: cursor, Limit: 1})
		if err != nil {
			t.Fatalf("page 3: %v", err)
		}
		if len(page3) != 1 || page3[0].ID != "ss-1" || cursor != "" {
			t.Fatalf("page 3 = %+v cursor %q, want [ss-1] without a cursor", page3, cursor)
		}
	})

	t.Run("stores.pg-sessions-snapshot-complete", func(t *testing.T) {
		s, _ := newRemediationSessions(t, "sessbulk", nil)
		const total = 1601
		for i := range total {
			remediationAppend(t, ctx, s, fmt.Sprintf("sb-%04d", i))
		}
		want := make([]string, 0, total)
		for i := total - 1; i >= 0; i-- {
			want = append(want, fmt.Sprintf("sb-%04d", i))
		}
		seen := make(map[string]int, total)
		var order []string
		cursor := ""
		pages := 0
		for {
			var page []stores.SessionMeta
			var err error
			page, cursor, err = s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: cursor, Limit: 200})
			if err != nil {
				t.Fatalf("page %d: %v", pages+1, err)
			}
			if len(page) == 0 {
				break
			}
			pages++
			if pages == 4 {
				// Unseen sessions change activity mid-listing.
				if _, err := s.Append(ctx, "sb-0005", 1, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "bump"}}}); err != nil {
					t.Fatalf("bump sb-0005: %v", err)
				}
			}
			for _, m := range page {
				seen[m.ID]++
				order = append(order, m.ID)
			}
			if cursor == "" {
				break
			}
		}
		if len(order) != total {
			t.Fatalf("listed %d sessions, want %d", len(order), total)
		}
		for id, n := range seen {
			if n != 1 {
				t.Fatalf("session %s returned %d times, want exactly once", id, n)
			}
		}
		if strings.Join(order, ",") != strings.Join(want, ",") {
			t.Fatal("listing order drifted from the materialized snapshot order")
		}
	})

	t.Run("stores.pg-sessions-cursor-expiration", func(t *testing.T) {
		clk := &advClock{now: time.Now()}
		s, _ := newRemediationSessions(t, "sessexpire", clk)
		remediationAppend(t, ctx, s, "se-1")
		remediationAppend(t, ctx, s, "se-2")
		_, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		clk.Advance(stores.LeaseTTL + time.Minute)
		_, _, err = s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: cursor})
		if !invalidCursorPrefix(err) {
			t.Fatalf("expired continuation err = %v, want invalid cursor", err)
		}
	})

	t.Run("stores.pg-sessions-cursor-pruned", func(t *testing.T) {
		clk := &advClock{now: time.Now()}
		s, db := newRemediationSessions(t, "sessprune", clk)
		remediationAppend(t, ctx, s, "sp-1")
		remediationAppend(t, ctx, s, "sp-2")
		if _, _, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1}); err != nil {
			t.Fatalf("page 1: %v", err)
		}
		clk.Advance(stores.LeaseTTL + time.Minute)
		if _, _, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1}); err != nil {
			t.Fatalf("first page after expiry: %v", err)
		}
		if n := count(t, db, `SELECT count(*) FROM session_cursor`); n != 1 {
			t.Fatalf("Sessions left %d cursors, want the fresh one only", n)
		}
		// Purge prunes expired headers inside its own transaction.
		remediationAppend(t, ctx, s, "sp-3")
		if _, _, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1}); err != nil {
			t.Fatalf("page 1: %v", err)
		}
		clk.Advance(stores.LeaseTTL + time.Minute)
		if _, err := s.Purge(ctx, clk.now.Add(time.Hour)); err != nil {
			t.Fatalf("Purge: %v", err)
		}
		if n := count(t, db, `SELECT count(*) FROM session_cursor`); n != 0 {
			t.Fatalf("Purge left %d expired cursors, want 0", n)
		}
		if n := count(t, db, `SELECT count(*) FROM session_cursor_item`); n != 0 {
			t.Fatalf("Purge left %d cursor items, want 0", n)
		}
	})

	t.Run("stores.pg-sessions-cursor-owner-scope", func(t *testing.T) {
		s, _ := newRemediationSessions(t, "sessscope", nil)
		remediationAppend(t, ctx, s, "sc-1")
		remediationAppend(t, ctx, s, "sc-2")
		_, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		other := types.SessionOwner{Tenant: bindPrincipal.Tenant, Subject: "someone-else"}
		_, _, err = s.Sessions(ctx, other, stores.SessionQuery{After: cursor})
		if !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("foreign owner continuation err = %v, want ErrSessionForbidden", err)
		}
	})

	t.Run("stores.pg-sessions-cursor-membership", func(t *testing.T) {
		s, db := newRemediationSessions(t, "sessmember", nil)
		remediationAppend(t, ctx, s, "sm-1")
		remediationAppend(t, ctx, s, "sm-2")
		remediationAppend(t, ctx, s, "sm-3")
		_, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 2})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		// New sessions and filter changes after materialization stay out.
		remediationAppend(t, ctx, s, "sm-new")
		if _, err := db.Pool().Exec(ctx, `UPDATE session_record SET archived = true WHERE session_id = 'sm-2'`); err != nil {
			t.Fatalf("archive mid-listing: %v", err)
		}
		page2, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: cursor})
		if err != nil {
			t.Fatalf("page 2: %v", err)
		}
		if len(page2) != 1 || page2[0].ID != "sm-1" {
			t.Fatalf("page 2 = %+v, want frozen membership [sm-1]", page2)
		}
		if cursor != "" {
			t.Fatal("continuation returned a cursor at the end of the snapshot")
		}
	})

	t.Run("stores.pg-sessions-cursor-invalid", func(t *testing.T) {
		s, _ := newRemediationSessions(t, "sessinvalid", nil)
		remediationAppend(t, ctx, s, "si-1")
		remediationAppend(t, ctx, s, "si-2")
		_, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		for name, bad := range map[string]string{
			"malformed": "not-a-cursor",
			"missing":   encodeTestCursor("c0000000000000000missing", 0),
		} {
			if _, _, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: bad}); !invalidCursorPrefix(err) {
				t.Fatalf("%s cursor err = %v, want invalid cursor", name, err)
			}
		}
		if _, _, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: cursor, Kinds: []stores.SessionKind{stores.SessionFork}}); !invalidCursorPrefix(err) {
			t.Fatalf("filter-mismatched cursor err = %v, want invalid cursor", err)
		}
	})

	t.Run("stores.purge-reads-candidates-only", func(t *testing.T) {
		clk := &advClock{now: time.Now()}
		s, db := newRemediationSessions(t, "purgecand", clk)
		remediationAppend(t, ctx, s, "pc-pin")
		remediationAppend(t, ctx, s, "pc-gone")
		if _, err := db.Pool().Exec(ctx, `ALTER TABLE `+histQuote(db.Schema())+`.session_record DROP COLUMN history`); err != nil {
			t.Fatalf("drop history column: %v", err)
		}
		clk.Advance(48 * time.Hour)
		tx, err := db.Pool().Begin(ctx)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer tx.Rollback(ctx) //nolint:errcheck
		if _, err := tx.Exec(ctx, `SELECT 1 FROM `+histQuote(db.Schema())+`.session_record WHERE session_id = 'pc-pin' FOR UPDATE`); err != nil {
			t.Fatalf("lock pc-pin: %v", err)
		}
		type purgeResult struct {
			n   int
			err error
		}
		ch := make(chan purgeResult, 1)
		go func() {
			n, err := s.Purge(ctx, clk.Now())
			ch <- purgeResult{n: n, err: err}
		}()
		deadline := time.Now().Add(15 * time.Second)
		for {
			// A row-lock wait is a transactionid lock with no relation, so
			// the waiter is the backend that waits on a lock and queries
			// the locked table.
			waiting := count(t, db, `SELECT count(*)
				FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
				WHERE NOT l.granted AND l.locktype = 'transactionid'
				  AND a.wait_event_type = 'Lock'
				  AND a.query LIKE '%session_record%' AND a.query LIKE '%FOR UPDATE%'`)
			if waiting > 0 {
				break
			}
			select {
			case res := <-ch:
				t.Fatalf("Purge returned before blocking: n=%d err=%v", res.n, res.err)
			default:
			}
			if time.Now().After(deadline) {
				rows, qerr := db.Pool().Query(ctx,
					`SELECT a.pid, a.state, a.wait_event_type, a.wait_event, l.granted, l.mode, left(a.query, 120)
					 FROM pg_stat_activity a LEFT JOIN pg_locks l ON l.pid = a.pid
					 WHERE a.datname = current_database() AND a.pid <> pg_backend_pid()`)
				if qerr != nil {
					t.Fatalf("Purge never blocked on the locked candidate; activity query failed: %v", qerr)
				}
				var snapshot []string
				for rows.Next() {
					var pid int
					var state, waitEventType, waitEvent, query string
					var granted *bool
					var mode *string
					if err := rows.Scan(&pid, &state, &waitEventType, &waitEvent, &granted, &mode, &query); err != nil {
						rows.Close()
						t.Fatalf("Purge never blocked on the locked candidate; activity scan failed: %v", err)
					}
					snapshot = append(snapshot, fmt.Sprintf("pid=%d state=%s wait=%s/%s granted=%v mode=%v query=%q",
						pid, state, waitEventType, waitEvent, granted, mode, query))
				}
				rows.Close()
				t.Fatalf("Purge never blocked on the locked candidate; activity: %s", strings.Join(snapshot, " | "))
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, err := tx.Exec(ctx, `UPDATE `+histQuote(db.Schema())+`.session_record SET payload = convert_to(jsonb_set(convert_from(payload,'utf8')::jsonb, '{payload,pinned}', 'true'::jsonb)::text, 'UTF8') WHERE session_id = 'pc-pin'`); err != nil {
			t.Fatalf("pin pc-pin: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		select {
		case res := <-ch:
			if res.err != nil {
				t.Fatalf("Purge: %v", res.err)
			}
			if res.n != 1 {
				t.Fatalf("Purge removed %d sessions, want 1", res.n)
			}
		case <-time.After(15 * time.Second):
			t.Fatal("Purge did not finish after the lock was released")
		}
		if n := count(t, db, `SELECT count(*) FROM session_record WHERE session_id = 'pc-pin'`); n != 1 {
			t.Fatalf("Purge removed pinned pc-pin, want it alive")
		}
		if n := count(t, db, `SELECT count(*) FROM session_record WHERE session_id = 'pc-gone'`); n != 0 {
			t.Fatalf("Purge left pc-gone alive, want it purged")
		}
	})
}

func encodeTestCursor(cursorID string, ordinal int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%d", cursorID, ordinal)))
}

func TestSessionRemediation(t *testing.T) {
	ctx := t.Context()

	t.Run("cursor-format-continuation", func(t *testing.T) {
		s, db := newRemediationSessions(t, "sessformat", nil)
		remediationAppend(t, ctx, s, "sf-1")
		remediationAppend(t, ctx, s, "sf-2")
		remediationAppend(t, ctx, s, "sf-3")
		page1, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		if len(page1) != 1 || page1[0].ID != "sf-3" || cursor == "" {
			t.Fatalf("page 1 = %+v cursor %q, want [sf-3] with a cursor", page1, cursor)
		}
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			t.Fatalf("cursor is not base64 RawURLEncoding: %v", err)
		}
		id, ord, ok := strings.Cut(string(raw), ":")
		if !ok || !strings.HasPrefix(id, "c") || ord != "1" {
			t.Fatalf("cursor payload %q, want <cursor-id>:<ordinal> with the first ordinal", raw)
		}
		if n := count(t, db, `SELECT count(*) FROM session_cursor WHERE cursor_id = $1`, id); n != 1 {
			t.Fatalf("cursor id %q matches %d session_cursor rows, want 1", id, n)
		}
		if encodeTestCursor(id, 1) != cursor {
			t.Fatalf("re-encoded cursor %q differs from the returned one", cursor)
		}
		page2, cursor2, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: cursor, Limit: 1})
		if err != nil {
			t.Fatalf("page 2: %v", err)
		}
		if len(page2) != 1 || page2[0].ID != "sf-2" || cursor2 == "" {
			t.Fatalf("page 2 = %+v cursor %q, want [sf-2] with a cursor", page2, cursor2)
		}
		page3, cursor3, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: cursor2, Limit: 1})
		if err != nil {
			t.Fatalf("page 3: %v", err)
		}
		if len(page3) != 1 || page3[0].ID != "sf-1" || cursor3 != "" {
			t.Fatalf("page 3 = %+v cursor %q, want [sf-1] without a cursor", page3, cursor3)
		}
	})

	t.Run("cursor-untrusted-ordinal", func(t *testing.T) {
		s, _ := newRemediationSessions(t, "sessordinal", nil)
		remediationAppend(t, ctx, s, "su-1")
		remediationAppend(t, ctx, s, "su-2")
		_, cursor, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{Limit: 1})
		if err != nil {
			t.Fatalf("page 1: %v", err)
		}
		raw, err := base64.RawURLEncoding.DecodeString(cursor)
		if err != nil {
			t.Fatalf("decode cursor: %v", err)
		}
		id, _, _ := strings.Cut(string(raw), ":")
		// A session appended after materialization stays outside the frozen membership.
		remediationAppend(t, ctx, s, "su-late")

		negative := encodeTestCursor(id, -1)
		page, next, err := s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: negative})
		if !invalidCursorPrefix(err) {
			t.Fatalf("negative ordinal err = %v, want invalid cursor", err)
		}
		if errors.Is(err, types.ErrSessionForbidden) {
			t.Fatal("negative ordinal treated as an integrity violation, want a page position error")
		}
		if len(page) != 0 || next != "" {
			t.Fatalf("negative ordinal returned %+v cursor %q, want no sessions", page, next)
		}

		huge := encodeTestCursor(id, math.MaxInt64)
		page, next, err = s.Sessions(ctx, remediationOwner(), stores.SessionQuery{After: huge})
		if err != nil {
			t.Fatalf("huge ordinal: %v", err)
		}
		if len(page) != 0 || next != "" {
			t.Fatalf("huge ordinal returned %+v cursor %q, want an empty page without a cursor", page, next)
		}
	})
}

func TestSessionCascadeRemediation(t *testing.T) {
	ctx := context.Background()

	type cascadeStores struct {
		sessions *postgres.SessionLog
		runs     *postgres.Runs
		outputs  *postgres.Outputs
		cps      *postgres.Checkpoints
	}
	build := func(t *testing.T, name string, failing bool) (*postgres.DB, cascadeStores) {
		t.Helper()
		db := newDB(t, bindSchema(name))
		runs := postgres.NewRuns(db)
		outputs := postgres.NewOutputs(db)
		cps := postgres.NewCheckpoints(db)
		dependents := []stores.SessionDependent{runs, outputs, cps}
		if failing {
			dependents = append(dependents, dependentFunc(func(context.Context, string) error {
				return errors.New("injected cascade failure")
			}))
		}
		sessions := postgres.NewSessionLog(db,
			postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
			postgres.WithSessionDependents(dependents...))
		return db, cascadeStores{sessions: sessions, runs: runs, outputs: outputs, cps: cps}
	}
	seed := func(t *testing.T, ctx context.Context, cs cascadeStores) {
		t.Helper()
		remediationAppend(t, ctx, cs.sessions, "cs-1")
		if _, err := cs.outputs.Put(ctx, types.RunInfo{SessionID: "cs-1", Principal: bindPrincipal}, []types.Block{types.Text{Text: "bytes"}}); err != nil {
			t.Fatalf("Put output: %v", err)
		}
		if _, err := cs.runs.Start(ctx, stores.Run{RunID: "cs-r1", SessionID: "cs-1"}, stores.LeaseTTL); err != nil {
			t.Fatalf("Start run: %v", err)
		}
		if _, err := cs.cps.Put(ctx, stores.Checkpoint{SessionID: "cs-1", RunID: "cs-r1", Flow: "f"}); err != nil {
			t.Fatalf("Put checkpoint: %v", err)
		}
	}
	survivorCounts := map[string]string{
		"session_record":    `SELECT count(*) FROM session_record`,
		"run_record":        `SELECT count(*) FROM run_record`,
		"output_record":     `SELECT count(*) FROM output_record`,
		"output_claim":      `SELECT count(*) FROM output_claim`,
		"checkpoint_record": `SELECT count(*) FROM checkpoint_record`,
	}
	assertCounts := func(t *testing.T, db *postgres.DB, want map[string]int) {
		t.Helper()
		for name, q := range survivorCounts {
			if got := count(t, db, q); got != want[name] {
				t.Fatalf("%s rows = %d, want %d", name, got, want[name])
			}
		}
	}
	alive := make(map[string]int, len(survivorCounts))
	for name := range survivorCounts {
		alive[name] = 1
	}
	gone := make(map[string]int, len(survivorCounts))
	for name := range survivorCounts {
		gone[name] = 0
	}

	t.Run("stores.pg-cascade-in-one-transaction", func(t *testing.T) {
		db, cs := build(t, "cascadecommit", false)
		seed(t, ctx, cs)
		if err := cs.sessions.Delete(ctx, "cs-1"); err != nil {
			t.Fatalf("Delete: %v", err)
		}
		assertCounts(t, db, gone)

		// A failing dependent rolls the whole delete back: the session and
		// every dependent row survive.
		db, cs = build(t, "cascaderollback", true)
		seed(t, ctx, cs)
		if err := cs.sessions.Delete(ctx, "cs-1"); err == nil {
			t.Fatal("Delete with a failing dependent returned nil, want error")
		}
		assertCounts(t, db, alive)

		// EraseSessions rides the same transaction too.
		if _, err := cs.sessions.EraseSessions(ctx, bindPrincipal.Tenant, bindPrincipal.Subject); err == nil {
			t.Fatal("EraseSessions with a failing dependent returned nil error, want error")
		}
		assertCounts(t, db, alive)
	})

	t.Run("stores.pg-purge-rollback", func(t *testing.T) {
		db, cs := build(t, "cascadepurge", true)
		seed(t, ctx, cs)
		if _, err := cs.sessions.Purge(ctx, time.Now().Add(time.Hour)); err == nil {
			t.Fatal("Purge with a failing dependent returned nil error, want error")
		}
		assertCounts(t, db, alive)
	})
}

func sessionExists(t *testing.T, db *postgres.DB, id string) bool {
	t.Helper()
	return count(t, db, `SELECT count(*) FROM session_record WHERE session_id = $1`, id) == 1
}

// A row-lock wait is a transactionid lock with no relation, so the waiter
// is the backend that waits on a lock and queries the locked table.
func purgeWaitsOnSessionRow(t *testing.T, db *postgres.DB) int {
	t.Helper()
	return count(t, db, `SELECT count(*)
		FROM pg_locks l JOIN pg_stat_activity a ON a.pid = l.pid
		WHERE NOT l.granted AND l.locktype = 'transactionid'
		  AND a.wait_event_type = 'Lock'
		  AND a.query LIKE '%session_record%' AND a.query LIKE '%FOR UPDATE%'`)
}

func TestSessionPurgeEligibility(t *testing.T) {
	ctx := context.Background()

	t.Run("archived pinned and held sessions survive an aged purge", func(t *testing.T) {
		clk := &advClock{now: time.Now().UTC()}
		s, db := newRemediationSessions(t, "purgeeligible", clk)
		for _, id := range []string{"pe-plain", "pe-held", "pe-pinned", "pe-arch-old"} {
			remediationAppend(t, ctx, s, id)
		}
		clk.Advance(100 * 24 * time.Hour)
		remediationAppend(t, ctx, s, "pe-arch-young")
		if _, err := db.Pool().Exec(ctx,
			`UPDATE `+histQuote(db.Schema())+`.session_record SET archived = true WHERE session_id IN ('pe-arch-old', 'pe-arch-young')`); err != nil {
			t.Fatalf("archive: %v", err)
		}
		if _, err := db.Pool().Exec(ctx,
			`UPDATE `+histQuote(db.Schema())+`.session_record SET payload = convert_to(jsonb_set(convert_from(payload,'utf8')::jsonb, '{payload,pinned}', 'true'::jsonb)::text, 'UTF8') WHERE session_id = 'pe-pinned'`); err != nil {
			t.Fatalf("pin: %v", err)
		}
		if _, err := db.Pool().Exec(ctx,
			`UPDATE `+histQuote(db.Schema())+`.session_record SET payload = convert_to(jsonb_set(convert_from(payload,'utf8')::jsonb, '{payload,hold}', '"case-42"'::jsonb)::text, 'UTF8') WHERE session_id = 'pe-held'`); err != nil {
			t.Fatalf("hold: %v", err)
		}
		clk.Advance(100 * 24 * time.Hour)
		remediationAppend(t, ctx, s, "pe-fresh")
		n, err := s.Purge(ctx, clk.Now())
		if err != nil {
			t.Fatalf("Purge: %v", err)
		}
		if n != 2 {
			t.Fatalf("Purge removed %d sessions, want 2", n)
		}
		for _, id := range []string{"pe-fresh", "pe-held", "pe-pinned", "pe-arch-young"} {
			if !sessionExists(t, db, id) {
				t.Fatalf("Purge removed %s, want it alive", id)
			}
		}
	})

	t.Run("active lease blocks purge and a suspended run does not", func(t *testing.T) {
		clk := &advClock{now: time.Now().UTC()}
		db := newDB(t, bindSchema("purgelease"), postgres.WithClock(clk.Now))
		runs := postgres.NewRuns(db)
		cps := postgres.NewCheckpoints(db)
		s := postgres.NewSessionLog(db,
			postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
			postgres.WithSessionLeases(runs))
		remediationAppend(t, ctx, s, "pl-active")
		remediationAppend(t, ctx, s, "pl-suspended")
		seedRun(t, ctx, runs, "pl-active", "pl-run-active", 365*24*time.Hour)
		l := seedRun(t, ctx, runs, "pl-suspended", "pl-run-suspended", 365*24*time.Hour)
		suspendRun(t, ctx, runs, cps, l, "pl-suspended", "")
		clk.Advance(48 * time.Hour)
		n, err := s.Purge(ctx, clk.Now())
		if err != nil {
			t.Fatalf("Purge: %v", err)
		}
		if n != 1 {
			t.Fatalf("Purge removed %d sessions, want 1", n)
		}
		if sessionExists(t, db, "pl-suspended") {
			t.Fatal("Purge left suspended pl-suspended alive, want it purged")
		}
		if !sessionExists(t, db, "pl-active") {
			t.Fatal("Purge removed leased pl-active, want it alive")
		}
	})

	t.Run("eligibility changes before the row lock is released", func(t *testing.T) {
		cases := map[string]func(t *testing.T, ctx context.Context, tx pgx.Tx, db *postgres.DB, clk *advClock){
			"pin": func(t *testing.T, ctx context.Context, tx pgx.Tx, db *postgres.DB, clk *advClock) {
				if _, err := tx.Exec(ctx, `UPDATE `+histQuote(db.Schema())+`.session_record SET payload = convert_to(jsonb_set(convert_from(payload,'utf8')::jsonb, '{payload,pinned}', 'true'::jsonb)::text, 'UTF8') WHERE session_id = 'pr-1'`); err != nil {
					t.Fatalf("pin pr-1: %v", err)
				}
			},
			"hold": func(t *testing.T, ctx context.Context, tx pgx.Tx, db *postgres.DB, clk *advClock) {
				if _, err := tx.Exec(ctx, `UPDATE `+histQuote(db.Schema())+`.session_record SET payload = convert_to(jsonb_set(convert_from(payload,'utf8')::jsonb, '{payload,hold}', '"case-42"'::jsonb)::text, 'UTF8') WHERE session_id = 'pr-1'`); err != nil {
					t.Fatalf("hold pr-1: %v", err)
				}
			},
			"archive": func(t *testing.T, ctx context.Context, tx pgx.Tx, db *postgres.DB, clk *advClock) {
				if _, err := tx.Exec(ctx, `UPDATE `+histQuote(db.Schema())+`.session_record SET archived = true WHERE session_id = 'pr-1'`); err != nil {
					t.Fatalf("archive pr-1: %v", err)
				}
			},
			"append": func(t *testing.T, ctx context.Context, tx pgx.Tx, db *postgres.DB, clk *advClock) {
				if _, err := tx.Exec(ctx,
					`UPDATE `+histQuote(db.Schema())+`.session_record SET version = version + 1, payload = convert_to(jsonb_set(jsonb_set(convert_from(payload,'utf8')::jsonb, '{payload,last_activity}', to_jsonb($1::timestamptz)), '{payload,messages}', '2'::jsonb)::text, 'UTF8') WHERE session_id = 'pr-1'`,
					clk.Now()); err != nil {
					t.Fatalf("append pr-1: %v", err)
				}
			},
		}
		for name, mutate := range cases {
			t.Run(name, func(t *testing.T) {
				clk := &advClock{now: time.Now().UTC()}
				s, db := newRemediationSessions(t, "purgerace"+name, clk)
				remediationAppend(t, ctx, s, "pr-1")
				clk.Advance(100 * 24 * time.Hour)
				cutoff := clk.Now().Add(-30 * 24 * time.Hour)
				tx, err := db.Pool().Begin(ctx)
				if err != nil {
					t.Fatalf("begin tx: %v", err)
				}
				defer tx.Rollback(ctx) //nolint:errcheck
				if _, err := tx.Exec(ctx, `SELECT 1 FROM `+histQuote(db.Schema())+`.session_record WHERE session_id = 'pr-1' FOR UPDATE`); err != nil {
					t.Fatalf("lock pr-1: %v", err)
				}
				type purgeResult struct {
					n   int
					err error
				}
				ch := make(chan purgeResult, 1)
				go func() {
					n, err := s.Purge(ctx, cutoff)
					ch <- purgeResult{n: n, err: err}
				}()
				deadline := time.Now().Add(15 * time.Second)
				for purgeWaitsOnSessionRow(t, db) == 0 {
					select {
					case res := <-ch:
						t.Fatalf("Purge returned before blocking: n=%d err=%v", res.n, res.err)
					default:
					}
					if time.Now().After(deadline) {
						t.Fatal("Purge never blocked on the locked candidate")
					}
					time.Sleep(10 * time.Millisecond)
				}
				mutate(t, ctx, tx, db, clk)
				if err := tx.Commit(ctx); err != nil {
					t.Fatalf("commit: %v", err)
				}
				select {
				case res := <-ch:
					if res.err != nil {
						t.Fatalf("Purge: %v", res.err)
					}
					if res.n != 0 {
						t.Fatalf("Purge removed %d sessions, want 0", res.n)
					}
				case <-time.After(15 * time.Second):
					t.Fatal("Purge did not finish after the lock was released")
				}
				if !sessionExists(t, db, "pr-1") {
					t.Fatal("Purge removed pr-1 after an eligibility change under the lock, want it alive")
				}
			})
		}
	})
}
