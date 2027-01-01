package postgres_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestAuditChain(t *testing.T) {
	t.Run("concurrent appends keep one chain", func(t *testing.T) {
		db := newDB(t, "auditchain")
		audit := postgres.NewAuditLog(db)
		for round := range 3 {
			ctx := context.Background()
			sessionID := fmt.Sprintf("ac-s%d", round)
			const n = 20
			kinds := []stores.AuditKind{
				stores.AuditRunStarted, stores.AuditToolDecision, stores.AuditToolOutcome,
				stores.AuditRunFinished, stores.AuditErasure,
			}
			errs := make([]error, n)
			var wg sync.WaitGroup
			for i := range n {
				wg.Add(1)
				go func() {
					defer wg.Done()
					rec := stores.AuditRecord{
						Kind:      kinds[i%len(kinds)],
						SessionID: sessionID,
						Tenant:    fmt.Sprintf("t%d", i%3),
						Subject:   fmt.Sprintf("u%d", i%4),
						Reason:    fmt.Sprintf("r%d", i),
					}
					errs[i] = audit.Append(ctx, rec)
				}()
			}
			wg.Wait()
			for i, err := range errs {
				if err != nil {
					t.Fatalf("round %d: append %d: %v", round, i, err)
				}
			}
			pool, err := pgxpoolFor(t, "auditchain")
			if err != nil {
				t.Fatalf("round %d: pool: %v", round, err)
			}
			rows, err := pool.Query(ctx,
				fmt.Sprintf(`SELECT seq, prev_hash, hash FROM %s.audit_record WHERE session_id = $1 ORDER BY seq`, "auditchain"),
				sessionID)
			if err != nil {
				t.Fatalf("round %d: query: %v", round, err)
			}
			type chainRow struct {
				seq      int64
				prevHash string
				hash     string
			}
			var chain []chainRow
			for rows.Next() {
				var row chainRow
				if err := rows.Scan(&row.seq, &row.prevHash, &row.hash); err != nil {
					rows.Close()
					t.Fatalf("round %d: scan: %v", round, err)
				}
				chain = append(chain, row)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				t.Fatalf("round %d: rows: %v", round, err)
			}
			rows.Close()
			if len(chain) != n {
				t.Fatalf("round %d: %d rows, want %d", round, len(chain), n)
			}
			seen := map[int64]bool{}
			for i, row := range chain {
				want := int64(i + 1)
				if seen[row.seq] {
					t.Fatalf("round %d: duplicate seq %d", round, row.seq)
				}
				seen[row.seq] = true
				if row.seq != want {
					t.Fatalf("round %d: seq %d, want %d", round, row.seq, want)
				}
				if i == 0 {
					if row.prevHash != "" {
						t.Fatalf("round %d: first record prev_hash %q, want empty", round, row.prevHash)
					}
					continue
				}
				prev := chain[i-1]
				if row.prevHash != prev.hash {
					t.Fatalf("round %d: seq %d prev_hash %q != previous hash %q for seq %d", round, row.seq, row.prevHash, prev.hash, prev.seq)
				}
			}
		}
	})

	t.Run("stores.pg-audit-reconstruct-parity", func(t *testing.T) {
		db := newDB(t, "auditparity")
		audit := postgres.NewAuditLog(db)
		ctx := context.Background()
		const sessionID = "s-parity"
		records := []stores.AuditRecord{
			{Kind: stores.AuditRunStarted, SessionID: sessionID, Tenant: "acme", RunID: "r1"},
			{Kind: stores.AuditModelCall, SessionID: sessionID, Tenant: "acme", RunID: "r1", ReleaseID: "rel-7"},
			{Kind: stores.AuditModelCall, SessionID: sessionID, Tenant: "acme", RunID: "r1", PromptName: "support", PromptVersion: "p3"},
			{Kind: stores.AuditRunFinished, SessionID: sessionID, Tenant: "acme", RunID: "r1", ReleaseID: "rel-7", Variant: "canary", PromptName: "support", PromptVersion: "p3"},
		}
		for i, rec := range records {
			if err := audit.Append(ctx, rec); err != nil {
				t.Fatalf("append %d: %v", i, err)
			}
		}
		for i, rec := range []stores.AuditRecord{
			{Kind: stores.AuditRunStarted, SessionID: "s-other", Tenant: "other", RunID: "r2"},
			{Kind: stores.AuditRunFinished, SessionID: "s-other", Tenant: "other", RunID: "r2"},
		} {
			if err := audit.Append(ctx, rec); err != nil {
				t.Fatalf("other append %d: %v", i, err)
			}
		}
		var wg sync.WaitGroup
		errs := make([]error, 2)
		cutoff := time.Now().Add(time.Hour)
		for i := range errs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, errs[i] = audit.Purge(ctx, "other", cutoff)
			}()
		}
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("purge %d: %v", i, err)
			}
		}
		trail, err := stores.Reconstruct(ctx, audit, reconstructSession{}, sessionID)
		if err != nil {
			t.Fatalf("Reconstruct: %v", err)
		}
		if trail.Broken != nil {
			t.Fatalf("Reconstruct reported a chain break: %+v", *trail.Broken)
		}
		if len(trail.Records) != len(records) {
			t.Fatalf("Reconstruct returned %d records, want %d", len(trail.Records), len(records))
		}
		for i, want := range records {
			got := trail.Records[i].Rec
			if got.ReleaseID != want.ReleaseID || got.Variant != want.Variant ||
				got.PromptName != want.PromptName || got.PromptVersion != want.PromptVersion {
				t.Fatalf("record %d identity fields = (%q,%q,%q,%q), want (%q,%q,%q,%q)", i,
					got.ReleaseID, got.Variant, got.PromptName, got.PromptVersion,
					want.ReleaseID, want.Variant, want.PromptName, want.PromptVersion)
			}
		}
	})
}

type reconstructSession struct{}

func (reconstructSession) Load(context.Context, string) (stores.History, error) {
	return stores.History{}, nil
}

func (reconstructSession) Append(context.Context, string, int64, ...types.Message) (int64, error) {
	return 0, nil
}

func (reconstructSession) Purge(context.Context, time.Time) (int, error) { return 0, nil }

func (reconstructSession) Delete(context.Context, string) error { return nil }
