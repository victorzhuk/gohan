package permission

import (
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestPendingLimiterReleaseDeletesZeroCount(t *testing.T) {
	l := NewPendingLimiter(2)
	for range 2 {
		if err := l.Add("op", "acme"); err != nil {
			t.Fatalf("Add within the cap: %v", err)
		}
	}
	l.Release("op", "acme")
	if got := l.counts["acme\x00op"]; got != 1 {
		t.Fatalf("count after first release = %d, want 1", got)
	}
	l.Release("op", "acme")
	if _, ok := l.counts["acme\x00op"]; ok {
		t.Fatal("zero-count key retained after Release")
	}
	if len(l.counts) != 0 {
		t.Fatalf("counts retained after release: %v", l.counts)
	}
	l.Release("missing", "acme")
	if len(l.counts) != 0 {
		t.Fatalf("unknown Release created a key: %v", l.counts)
	}
	if err := l.Add("op", "acme"); err != nil {
		t.Fatalf("Add after release: %v", err)
	}
}

func TestPendingLimiter(t *testing.T) {
	l := NewPendingLimiter(1)
	if err := l.Add("op", "acme"); err != nil {
		t.Fatalf("first pending: %v", err)
	}
	err := l.Add("op", "acme")
	var limit *types.LimitExceededError
	if !errors.As(err, &limit) || limit.Limit != "pending_approvals" {
		t.Fatalf("second pending: got %v, want *LimitExceededError{pending_approvals}", err)
	}
	l.Release("op", "acme")
	if err := l.Add("op", "acme"); err != nil {
		t.Fatalf("released slot not reusable: %v", err)
	}
	l2 := NewPendingLimiter(0)
	if err := l2.Add("op", "acme"); err != nil {
		t.Fatalf("zero cap must fall back to the default: %v", err)
	}
}
