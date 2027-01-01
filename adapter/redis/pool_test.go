package redis

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/victorzhuk/gohan/core/types"
)

func TestPoolValidate(t *testing.T) {
	base := PoolConfig{Name: "p", Limit: 10, Window: time.Second}
	cases := []struct {
		name    string
		mutate  func(*PoolConfig)
		want    string
		wantCtx string
	}{
		{"empty name", func(c *PoolConfig) { c.Name = "" }, "name is empty", `pool ""`},
		{"zero limit", func(c *PoolConfig) { c.Limit = 0 }, "limit must be positive", `pool "p"`},
		{"negative limit", func(c *PoolConfig) { c.Limit = -1 }, "limit must be positive", `pool "p"`},
		{"zero window", func(c *PoolConfig) { c.Window = 0 }, "window below 1ms", `pool "p"`},
		{"sub-millisecond window", func(c *PoolConfig) { c.Window = time.Microsecond }, "window below 1ms", `pool "p"`},
		{"negative queue wait", func(c *PoolConfig) { c.QueueWait = -time.Second }, "queue wait is negative", `pool "p"`},
		{"negative anomaly factor", func(c *PoolConfig) { c.AnomalyFactor = -1 }, "anomaly factor is negative", `pool "p"`},
		{"share above one", func(c *PoolConfig) { c.Shares = ClassShares{Interactive: 1.5, Agentic: 0.3, Batch: 0.2} }, "outside", `pool "p"`},
		{"share below zero", func(c *PoolConfig) { c.Shares = ClassShares{Interactive: 0.5, Agentic: -0.1, Batch: 0.6} }, "outside", `pool "p"`},
		{"zero interactive share", func(c *PoolConfig) { c.Shares = ClassShares{Interactive: 0, Agentic: 0.5, Batch: 0.5} }, "interactive share is zero", `pool "p"`},
		{"shares not summing to one", func(c *PoolConfig) { c.Shares = ClassShares{Interactive: 0.5, Agentic: 0.3, Batch: 0.3} }, "sum to 1", `pool "p"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := base
			tc.mutate(&cfg)
			err := cfg.validate()
			if err == nil {
				t.Fatal("validate = nil, want error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate err = %v, want containing %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.wantCtx) {
				t.Fatalf("validate err = %v, want pool name context %q", err, tc.wantCtx)
			}
		})
	}
	t.Run("valid defaults", func(t *testing.T) {
		if err := base.validate(); err != nil {
			t.Fatalf("validate err = %v, want nil", err)
		}
	})
}

func TestDefaultClassShares(t *testing.T) {
	shares := DefaultClassShares()
	if shares.Interactive != 0.5 || shares.Agentic != 0.3 || shares.Batch != 0.2 {
		t.Fatalf("DefaultClassShares = %+v, want 0.5/0.3/0.2", shares)
	}
}

func TestClassCaps(t *testing.T) {
	cases := []struct {
		name                string
		limit               int64
		shares              ClassShares
		wantI, wantA, wantB int64
	}{
		{"limit 10 default", 10, DefaultClassShares(), 5, 3, 2},
		{"limit 7 default", 7, DefaultClassShares(), 4, 2, 1},
		{"limit 13 fractional remainder", 13, DefaultClassShares(), 8, 3, 2},
		{"limit 10 custom", 10, ClassShares{Interactive: 0.1, Agentic: 0.45, Batch: 0.45}, 2, 4, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			i, a, b := classCaps(tc.limit, tc.shares)
			if i != tc.wantI || a != tc.wantA || b != tc.wantB {
				t.Fatalf("classCaps = %d/%d/%d, want %d/%d/%d", i, a, b, tc.wantI, tc.wantA, tc.wantB)
			}
			if i+a+b != tc.limit {
				t.Fatalf("caps %d+%d+%d != limit %d", i, a, b, tc.limit)
			}
		})
	}
}

func TestAdmitRejectsZeroCapClass(t *testing.T) {
	pool, err := NewPool(nil, PoolConfig{Name: "p", Limit: 2, Window: time.Second})
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	if _, err := pool.Admit(context.Background(), Admission{Class: types.Agentic}); err == nil {
		t.Fatal("Agentic admission with zero class cap succeeded")
	} else if errors.Is(err, ErrPoolExhausted) {
		t.Fatalf("zero-cap admission = %v, want a non-retryable refusal", err)
	}
}

func TestEncodeWaitSampleCarriesUniquePrefix(t *testing.T) {
	a, err := encodeWaitSample(time.Second)
	if err != nil {
		t.Fatalf("encodeWaitSample: %v", err)
	}
	b, err := encodeWaitSample(time.Second)
	if err != nil {
		t.Fatalf("encodeWaitSample: %v", err)
	}
	if a == b {
		t.Fatalf("wait samples collide: %q", a)
	}
	if !strings.HasPrefix(a, strconv.FormatInt(int64(time.Second), 10)+":") {
		t.Fatalf("wait sample %q does not start with the waited nanos", a)
	}
}

type budgetFakeClient struct {
	goredis.UniversalClient
	evalKeys  []string
	evalArgs  [][]any
	mget      []any
	seen      map[string]bool
	setnxHits int
}

func (c *budgetFakeClient) Eval(_ context.Context, _ string, keys []string, args ...any) *goredis.Cmd {
	c.evalKeys = append(c.evalKeys, keys...)
	c.evalArgs = append(c.evalArgs, append([]any(nil), args...))
	return goredis.NewCmdResult("100", nil)
}

func (c *budgetFakeClient) MGet(_ context.Context, _ ...string) *goredis.SliceCmd {
	return goredis.NewSliceResult(c.mget, nil)
}

func (c *budgetFakeClient) SetNX(_ context.Context, key string, _ any, _ time.Duration) *goredis.BoolCmd {
	c.setnxHits++
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	if c.seen[key] {
		return goredis.NewBoolResult(false, nil)
	}
	c.seen[key] = true
	return goredis.NewBoolResult(true, nil)
}

func TestSpendRejectsInvalidCost(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	pool, err := NewPool(nil, PoolConfig{Name: "p", Limit: 10, Window: time.Second}, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	for _, cost := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := pool.Spend(context.Background(), cost); !errors.Is(err, types.ErrInputInvalid) {
			t.Fatalf("Spend(%v) = %v, want types.ErrInputInvalid", cost, err)
		}
	}
}

func TestSpendUsesExtendedTTLAndHashTag(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	client := &budgetFakeClient{}
	pool, err := NewPool(client, PoolConfig{Name: "p", Limit: 10, Window: time.Second}, WithClock(func() time.Time { return now }))
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	if err := pool.Spend(context.Background(), 1); err != nil {
		t.Fatalf("Spend: %v", err)
	}
	if len(client.evalKeys) != 1 || client.evalKeys[0] != "gohan:{pool:p}:spend:2026-11-15" {
		t.Fatalf("spend keys = %v, want the pool hash-tagged day key", client.evalKeys)
	}
	if got := client.evalArgs[0][1]; got != strconv.FormatInt((9*24*time.Hour).Milliseconds(), 10) {
		t.Fatalf("spend TTL arg = %v, want 9 days in milliseconds", got)
	}
}

func TestSpendDeduplicatesCostAnomalyPerDay(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	clock := &now
	client := &budgetFakeClient{mget: []any{"1"}}
	anomalies := 0
	pool, err := NewPool(client,
		PoolConfig{Name: "p", Limit: 10, Window: time.Second, AnomalyFactor: 3},
		WithClock(func() time.Time { return *clock }),
		WithTelemetry(Telemetry{CostAnomaly: func() { anomalies++ }}))
	if err != nil {
		t.Fatalf("NewPool: %v", err)
	}
	for range 2 {
		if err := pool.Spend(context.Background(), 1); err != nil {
			t.Fatalf("Spend: %v", err)
		}
	}
	if anomalies != 1 {
		t.Fatalf("same-day anomalies = %d, want 1", anomalies)
	}
	*clock = clock.Add(24 * time.Hour)
	if err := pool.Spend(context.Background(), 1); err != nil {
		t.Fatalf("next-day Spend: %v", err)
	}
	if anomalies != 2 {
		t.Fatalf("anomalies after next day = %d, want 2", anomalies)
	}
}
