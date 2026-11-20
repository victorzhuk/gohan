//go:build full

package postgres_test

import (
	"context"
	"testing"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestBuildWiresTenantScopedRuns(t *testing.T) {
	ctx := context.Background()
	st, err := postgres.Build(ctx, dsn(t), types.CostTags{},
		postgres.WithSchema(bindSchema("tenancy")), postgres.WithAutoMigrate())
	if err != nil {
		t.Fatalf("postgres.Build: %v", err)
	}
	t1 := types.WithRunInfo(ctx, types.RunInfo{
		SessionID: "s-t1", RunID: "r-t1",
		Principal: types.Principal{Tenant: "t1", Subject: "u1"},
	})
	t2 := types.WithRunInfo(ctx, types.RunInfo{
		SessionID: "s-t2", RunID: "r-t2",
		Principal: types.Principal{Tenant: "t2", Subject: "u2"},
	})

	if _, err := st.Runs.Start(t1, stores.Run{RunID: "r-t1", SessionID: "s-t1", OperationID: "op-shared"}, stores.LeaseTTL); err != nil {
		t.Fatalf("start tenant t1: %v", err)
	}
	// The same operation id under a second tenant must start cleanly; a
	// cross-tenant OperationExistsError here means the rows share one
	// tenant stamp.
	if _, err := st.Runs.Start(t2, stores.Run{RunID: "r-t2", SessionID: "s-t2", OperationID: "op-shared"}, stores.LeaseTTL); err != nil {
		t.Fatalf("start tenant t2 with the same operation id: %v", err)
	}

	run1, err := st.Runs.ByOperation(ctx, "t1", "op-shared")
	if err != nil {
		t.Fatalf("ByOperation t1: %v", err)
	}
	if run1.RunID != "r-t1" {
		t.Fatalf("ByOperation t1 = run %s, want r-t1", run1.RunID)
	}
	run2, err := st.Runs.ByOperation(ctx, "t2", "op-shared")
	if err != nil {
		t.Fatalf("ByOperation t2: %v", err)
	}
	if run2.RunID != "r-t2" {
		t.Fatalf("ByOperation t2 = run %s, want r-t2", run2.RunID)
	}
}

func TestBuildWiresCheckpointRunInfo(t *testing.T) {
	ctx := context.Background()
	st, err := postgres.Build(ctx, dsn(t), types.CostTags{},
		postgres.WithSchema(bindSchema("tenancy_cp")), postgres.WithAutoMigrate())
	if err != nil {
		t.Fatalf("postgres.Build: %v", err)
	}
	t1 := types.WithRunInfo(ctx, types.RunInfo{
		SessionID: "s-cp", RunID: "r-cp",
		Principal: types.Principal{Tenant: "t1", Subject: "u1"},
	})
	// The checkpoint carries no RunID, so the store must stamp the run id
	// from the ctx run info for PendingInput to resolve it.
	if _, err := st.Checkpoints.Put(t1, stores.Checkpoint{SessionID: "s-cp"}); err != nil {
		t.Fatalf("put checkpoint: %v", err)
	}
	cp, _, err := st.Checkpoints.PendingInput(ctx, "r-cp")
	if err != nil {
		t.Fatalf("PendingInput by run id from run info: %v", err)
	}
	if cp.SessionID != "s-cp" {
		t.Fatalf("PendingInput session = %s, want s-cp", cp.SessionID)
	}
}
