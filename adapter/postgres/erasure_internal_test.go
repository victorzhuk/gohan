//go:build full

package postgres

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestEraseRefusesUnmigratedSchema(t *testing.T) {
	ctx := context.Background()
	schema := fmt.Sprintf("erase_pre11_%d", time.Now().UnixNano())
	pool := poolFor(t, schema)
	if _, err := Migrate(ctx, pool, MigrateOptions{Schema: schema, TargetVersion: 10}); err != nil {
		t.Fatalf("migrate to 10: %v", err)
	}
	p := types.Principal{Tenant: "t1", Subject: "u1", Scopes: []string{"session:read", "session:write"}}
	db, err := New(ctx, dsn(t), WithSchema(schema))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer db.Close()
	log := NewSessionLog(db, WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
		return p, true
	}))
	if _, err := log.Append(ctx, "s1", 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if _, err := log.EraseSessions(ctx, "t1", "u1"); err == nil {
		t.Fatal("erase on a schema without the record table succeeded, want the refusal")
	}
	if _, err := log.Load(ctx, "s1"); err != nil {
		t.Fatalf("refused erasure removed the session: %v", err)
	}
}

func TestRunEraseRefusesUnmigratedSchema(t *testing.T) {
	ctx := context.Background()
	schema := fmt.Sprintf("erase_run_pre11_%d", time.Now().UnixNano())
	pool := poolFor(t, schema)
	if _, err := Migrate(ctx, pool, MigrateOptions{Schema: schema, TargetVersion: 10}); err != nil {
		t.Fatalf("migrate to 10: %v", err)
	}
	db, err := New(ctx, dsn(t), WithSchema(schema))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer db.Close()
	runs := NewRuns(db)
	if _, err := runs.Start(ctx, stores.Run{RunID: "r1", SessionID: "s1", State: stores.Running}, time.Minute); err != nil {
		t.Fatalf("start run: %v", err)
	}
	if _, err := runs.EraseSessions(ctx, []string{"s1"}); err == nil {
		t.Fatal("erase runs on a schema without the record table succeeded, want the refusal")
	}
	var n int
	if err := db.Pool().QueryRow(ctx, `SELECT count(*) FROM `+schema+`.run_record`).Scan(&n); err != nil {
		t.Fatalf("count runs: %v", err)
	}
	if n != 1 {
		t.Fatalf("run rows = %d, want the refusal to leave the run in place", n)
	}
}
