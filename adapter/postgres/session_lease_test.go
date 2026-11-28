//go:build full

package postgres_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// boolOnlyLeases is a genuine legacy holder: it implements only
// stores.SessionLeaseHolder, so the session operations keep their bool-only
// inspection when the wired store carries no probe.
type boolOnlyLeases struct{ live bool }

func (b boolOnlyLeases) SessionLeaseActive(_ context.Context, _ string) bool { return b.live }

var _ stores.SessionLeaseHolder = boolOnlyLeases{}

func TestSessionLeaseProbe(t *testing.T) {
	ctx := context.Background()

	t.Run("live run lease reports held", func(t *testing.T) {
		db := newDB(t, "lease_live")
		runs := postgres.NewRuns(db)
		if _, err := runs.Start(ctx, stores.Run{RunID: "r-live", SessionID: "s-live", State: stores.Running}, stores.LeaseTTL); err != nil {
			t.Fatalf("start run: %v", err)
		}
		held, err := runs.SessionLease(ctx, "s-live")
		if err != nil {
			t.Fatalf("SessionLease live err = %v, want nil", err)
		}
		if !held {
			t.Fatal("SessionLease live = false, want true for an unexpired run lease")
		}
	})

	t.Run("no rows reports free", func(t *testing.T) {
		db := newDB(t, "lease_absent")
		runs := postgres.NewRuns(db)
		held, err := runs.SessionLease(ctx, "s-absent")
		if err != nil {
			t.Fatalf("SessionLease absent err = %v, want nil for no matching row", err)
		}
		if held {
			t.Fatal("SessionLease absent = true, want (false, nil)")
		}
	})

	t.Run("expired lease reports free", func(t *testing.T) {
		clk := &advClock{now: time.Now().UTC()}
		db := newDB(t, "lease_expired", postgres.WithClock(clk.Now))
		runs := postgres.NewRuns(db)
		if _, err := runs.Start(ctx, stores.Run{RunID: "r-exp", SessionID: "s-exp", State: stores.Running}, stores.LeaseTTL); err != nil {
			t.Fatalf("start run: %v", err)
		}
		clk.Advance(stores.LeaseTTL + time.Second)
		held, err := runs.SessionLease(ctx, "s-exp")
		if err != nil {
			t.Fatalf("SessionLease expired err = %v, want nil", err)
		}
		if held {
			t.Fatal("SessionLease expired = true, want (false, nil) past the store-clock expiry")
		}
	})

	t.Run("database failure propagates", func(t *testing.T) {
		db := newDB(t, "lease_fail")
		runs := postgres.NewRuns(db)
		if _, err := db.Pool().Exec(ctx, `DROP TABLE `+histQuote(db.Schema())+`.run_record`); err != nil {
			t.Fatalf("drop run_record: %v", err)
		}
		held, err := runs.SessionLease(ctx, "s1")
		if err == nil {
			t.Fatal("SessionLease with a dropped run_record = nil error, want an inspection error")
		}
		if held {
			t.Fatal("SessionLease failure reported a live lease")
		}
		if errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("SessionLease failure err = %v, want a propagated database error", err)
		}
	})

	t.Run("cancellation propagates", func(t *testing.T) {
		db := newDB(t, "lease_cancel")
		runs := postgres.NewRuns(db)
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		held, err := runs.SessionLease(cctx, "s1")
		if err == nil {
			t.Fatal("SessionLease on a canceled context = nil error, want context.Canceled")
		}
		if held {
			t.Fatal("SessionLease on a canceled context reported a live lease")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled probe err = %v, want context.Canceled", err)
		}
	})
}

func TestSessionOperationsRefuseOnProbeFailure(t *testing.T) {
	ctx := context.Background()
	clk := &advClock{now: time.Now().UTC()}
	db := newDB(t, "lease_op_fail", postgres.WithClock(clk.Now))
	runs := postgres.NewRuns(db)
	s := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
		postgres.WithSessionLeases(runs))
	remediationAppend(t, ctx, s, "of-del")
	remediationAppend(t, ctx, s, "of-purge")
	clk.Advance(48 * time.Hour)
	if _, err := db.Pool().Exec(ctx, `DROP TABLE `+histQuote(db.Schema())+`.run_record`); err != nil {
		t.Fatalf("drop run_record: %v", err)
	}

	err := s.Delete(ctx, "of-del")
	if err == nil {
		t.Fatal("Delete ignored the probe failure")
	}
	if errors.Is(err, types.ErrRunActive) {
		t.Fatalf("Delete misread the failed probe as ErrRunActive: %v", err)
	}

	if _, err := s.Purge(ctx, clk.Now()); err == nil {
		t.Fatal("Purge ignored the probe failure")
	}

	if !sessionExists(t, db, "of-del") {
		t.Fatal("probe failure deleted of-del, want it alive")
	}
	if !sessionExists(t, db, "of-purge") {
		t.Fatal("probe failure purged of-purge, want it alive")
	}
}

func TestEraseSessionsRefuseOnProbeFailure(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, "lease_erase_fail")
	p := types.Principal{Tenant: "t1", Subject: "u1", Scopes: []string{"session:read", "session:write"}}
	runs := postgres.NewRuns(db)
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return p, true
	}), postgres.WithSessionLeases(runs))
	if _, err := log.Append(ctx, "ef-1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if _, err := db.Pool().Exec(ctx, `DROP TABLE `+histQuote(db.Schema())+`.run_record`); err != nil {
		t.Fatalf("drop run_record: %v", err)
	}
	if _, err := log.EraseSessions(ctx, "t1", "u1"); err == nil {
		t.Fatal("EraseSessions ignored the probe failure")
	} else if errors.Is(err, types.ErrRunActive) {
		t.Fatalf("EraseSessions misread the failed probe as ErrRunActive: %v", err)
	}
	if _, err := log.Load(ctx, "ef-1"); err != nil {
		t.Fatalf("refused erasure removed the session: %v", err)
	}
}

func TestBoolOnlyLeaseHolderCompatibility(t *testing.T) {
	ctx := context.Background()

	t.Run("delete refuses a live lease", func(t *testing.T) {
		db := newDB(t, "lease_bool_del")
		s := postgres.NewSessionLog(db,
			postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
			postgres.WithSessionLeases(boolOnlyLeases{live: true}))
		remediationAppend(t, ctx, s, "bl-del")
		err := s.Delete(ctx, "bl-del")
		if !errors.Is(err, types.ErrRunActive) {
			t.Fatalf("bool-only delete leased = %v, want ErrRunActive", err)
		}
		if !sessionExists(t, db, "bl-del") {
			t.Fatal("bool-only refusal deleted bl-del, want it alive")
		}
	})

	t.Run("delete proceeds when free", func(t *testing.T) {
		db := newDB(t, "lease_bool_free")
		s := postgres.NewSessionLog(db,
			postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
			postgres.WithSessionLeases(boolOnlyLeases{live: false}))
		remediationAppend(t, ctx, s, "bl-free")
		if err := s.Delete(ctx, "bl-free"); err != nil {
			t.Fatalf("bool-only delete free = %v, want nil", err)
		}
		if sessionExists(t, db, "bl-free") {
			t.Fatal("bool-only delete left bl-free alive, want it removed")
		}
	})

	t.Run("purge skips a live lease", func(t *testing.T) {
		clk := &advClock{now: time.Now().UTC()}
		db := newDB(t, "lease_bool_purge", postgres.WithClock(clk.Now))
		s := postgres.NewSessionLog(db,
			postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
			postgres.WithSessionLeases(boolOnlyLeases{live: true}))
		remediationAppend(t, ctx, s, "bl-purge")
		clk.Advance(48 * time.Hour)
		n, err := s.Purge(ctx, clk.Now())
		if err != nil {
			t.Fatalf("bool-only purge leased = %v, want nil", err)
		}
		if n != 0 {
			t.Fatalf("bool-only purge removed %d sessions, want 0", n)
		}
		if !sessionExists(t, db, "bl-purge") {
			t.Fatal("bool-only purge removed leased bl-purge, want it alive")
		}
	})

	t.Run("erasure refuses a live lease", func(t *testing.T) {
		db := newDB(t, "lease_bool_erase")
		p := types.Principal{Tenant: "t1", Subject: "u1", Scopes: []string{"session:read", "session:write"}}
		s := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
			return p, true
		}), postgres.WithSessionLeases(boolOnlyLeases{live: true}))
		if _, err := s.Append(ctx, "be-1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
			t.Fatalf("append: %v", err)
		}
		if _, err := s.EraseSessions(ctx, "t1", "u1"); !errors.Is(err, types.ErrRunActive) {
			t.Fatalf("bool-only erase leased = %v, want ErrRunActive", err)
		}
		if _, err := s.Load(ctx, "be-1"); err != nil {
			t.Fatalf("refused erasure removed the session: %v", err)
		}
	})
}
