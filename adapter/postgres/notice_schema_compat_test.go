//go:build full

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func newSchemaRuns(t *testing.T, schema string, clk *advClock) *postgres.Runs {
	t.Helper()
	db, err := postgres.New(context.Background(), dsn(t), postgres.WithSchema(schema), postgres.WithClock(clk.Now))
	if err != nil {
		t.Fatalf("postgres.New(%s): %v", schema, err)
	}
	t.Cleanup(db.Close)
	return postgres.NewRuns(db, postgres.WithRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
		return types.RunInfo{Principal: bindPrincipal}, true
	}))
}

func TestNoticeSchemaCompatibility(t *testing.T) {
	ctx := context.Background()
	schema := bindSchema("noticecompat")
	clk := &advClock{now: time.Now()}
	pool, err := pgxpoolFor(t, schema)
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	if _, err := postgres.Migrate(ctx, pool, postgres.MigrateOptions{Schema: schema, TargetVersion: 8}); err != nil {
		t.Fatalf("migrate schema to 8: %v", err)
	}
	s := newSchemaRuns(t, schema, clk)

	lf := startRun(t, ctx, s, "r-nc-fin", "s-nc-fin", "", stores.LeaseTTL)
	if err := s.Finish(ctx, lf, stores.Failed, nil, ""); err != nil {
		t.Fatalf("finish on schema 8: %v", err)
	}
	ls := startRun(t, ctx, s, "r-nc-sus", "s-nc-sus", "", stores.LeaseTTL)
	if err := s.Suspend(ctx, ls, "tok-nc-sus"); err != nil {
		t.Fatalf("suspend on schema 8: %v", err)
	}
	notices, err := s.Notices(ctx, 10)
	if err != nil {
		t.Fatalf("notices on schema 8: %v", err)
	}
	if len(notices) != 2 {
		t.Fatalf("notices on schema 8 = %d, want 2", len(notices))
	}
	for _, n := range notices {
		if n.Endpoint != "" {
			t.Fatalf("schema 8 notice %s carries endpoint %q, want empty", n.ID, n.Endpoint)
		}
	}

	if _, err := postgres.Migrate(ctx, pool, postgres.MigrateOptions{Schema: schema}); err != nil {
		t.Fatalf("migrate schema to head: %v", err)
	}
	s9 := newSchemaRuns(t, schema, clk)

	lf9 := startRun(t, ctx, s9, "r-nc-epf", "s-nc-epf", "", stores.LeaseTTL)
	if err := s9.FinishWithEndpoint(ctx, lf9, stores.Failed, nil, "", types.StopFailed, "https://hooks.example/finish"); err != nil {
		t.Fatalf("finish with endpoint: %v", err)
	}
	ls9 := startRun(t, ctx, s9, "r-nc-eps", "s-nc-eps", "", stores.LeaseTTL)
	if err := s9.SuspendWithEndpoint(ctx, ls9, "tok-nc-eps", types.AwaitingTool, "https://hooks.example/suspend"); err != nil {
		t.Fatalf("suspend with endpoint: %v", err)
	}
	notices, err = s9.Notices(ctx, 10)
	if err != nil {
		t.Fatalf("notices after upgrade: %v", err)
	}
	endpoints := map[string]bool{}
	for _, n := range notices {
		endpoints[n.Endpoint] = true
	}
	for _, want := range []string{"https://hooks.example/finish", "https://hooks.example/suspend"} {
		if !endpoints[want] {
			t.Fatalf("notices after upgrade miss endpoint %q, got %v", want, endpoints)
		}
	}
}
