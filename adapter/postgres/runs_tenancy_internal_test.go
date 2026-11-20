package postgres

import (
	"context"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestNewRunsDefaultsRunInfoFrom(t *testing.T) {
	s := NewRuns(nil)
	if s.info == nil {
		t.Fatal("NewRuns without WithRunInfo left the run info source nil")
	}
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{
		Principal: types.Principal{Tenant: "acme", Subject: "u1"},
	})
	if got := s.tenant(ctx); got != "acme" {
		t.Fatalf("tenant = %q, want acme", got)
	}
	if got := s.tenant(context.Background()); got != "" {
		t.Fatalf("tenant without run info = %q, want empty", got)
	}
}

func TestNewRunsOptionOverridesDefault(t *testing.T) {
	s := NewRuns(nil, WithRunInfo(func(context.Context) (types.RunInfo, bool) {
		return types.RunInfo{Principal: types.Principal{Tenant: "override"}}, true
	}))
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{
		Principal: types.Principal{Tenant: "acme", Subject: "u1"},
	})
	if got := s.tenant(ctx); got != "override" {
		t.Fatalf("tenant = %q, want override", got)
	}
}

func TestNewCheckpointsDefaultsRunInfoFrom(t *testing.T) {
	s := NewCheckpoints(nil)
	if s.runs == nil {
		t.Fatal("NewCheckpoints without WithCheckpointRunInfo left the run info source nil")
	}
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{RunID: "cp-run"})
	if ri, ok := s.runs(ctx); !ok || ri.RunID != "cp-run" {
		t.Fatalf("default source = (%v, %v), want run cp-run", ri, ok)
	}
}

func TestNewCheckpointsOptionOverridesDefault(t *testing.T) {
	s := NewCheckpoints(nil, WithCheckpointRunInfo(func(context.Context) (types.RunInfo, bool) {
		return types.RunInfo{RunID: "override"}, true
	}))
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{RunID: "cp-run"})
	if ri, ok := s.runs(ctx); !ok || ri.RunID != "override" {
		t.Fatalf("injected source = (%v, %v), want run override", ri, ok)
	}
}
