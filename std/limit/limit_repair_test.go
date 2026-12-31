package limit

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

func TestLimitRepairRelease(t *testing.T) {
	t.Run("endpoint-release-is-idempotent", func(t *testing.T) {
		l, err := New(1)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		e := l.Endpoint("a")
		rel, err := e.Acquire(context.Background())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}
		rel()
		done := make(chan struct{})
		go func() {
			rel()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
			t.Fatal("second release blocked instead of being a no-op")
		}
		if got := e.InFlight(); got != 0 {
			t.Fatalf("InFlight after double release = %d, want 0", got)
		}
		again, err := e.Acquire(context.Background())
		if err != nil {
			t.Fatalf("Acquire after double release: %v", err)
		}
		again()
	})

	t.Run("admission-release-is-idempotent", func(t *testing.T) {
		r := NewRegistry()
		adm, err := r.AdmissionFor(types.ModelProfile{Name: "p", MaxInFlight: 1}, "")
		if err != nil || adm == nil {
			t.Fatalf("AdmissionFor: adm=%v err=%v", adm, err)
		}
		rel, err := adm(context.Background())
		if err != nil {
			t.Fatalf("admission acquire: %v", err)
		}
		rel()
		done := make(chan struct{})
		go func() {
			rel()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(200 * time.Millisecond):
			t.Fatal("second admission release blocked instead of being a no-op")
		}
		again, err := adm(context.Background())
		if err != nil {
			t.Fatalf("admission acquire after double release: %v", err)
		}
		again()
	})

	t.Run("acquire-refuses-ended-context", func(t *testing.T) {
		l, err := New(1)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		e := l.Endpoint("a")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		rel, err := e.Acquire(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Acquire err = %v, want context.Canceled", err)
		}
		if rel != nil {
			t.Fatal("Acquire returned a release func with a refused context")
		}
		if got := e.InFlight(); got != 0 {
			t.Fatalf("InFlight after refused acquire = %d, want 0", got)
		}
		again, err := e.Acquire(context.Background())
		if err != nil {
			t.Fatalf("Acquire after refused acquire: %v", err)
		}
		again()
	})
}

func TestLimitRepairToolWallClock(t *testing.T) {
	t.Run("silent-tool-overrun-still-reports-max-wall-clock", func(t *testing.T) {
		st := chains.NewLimitsState()
		ctx := chains.WithLimitsState(context.Background(), st)
		tmw := ToolLimits(types.RunLimits{MaxWallClock: 10 * time.Millisecond})
		silent := types.ToolFunc(func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			<-ctx.Done()
			return types.ToolResult{}, nil
		})
		_, err := tmw(silent)(ctx, types.ToolUse{})
		var over *types.LimitExceededError
		if !errors.As(err, &over) || over.Limit != "MaxWallClock" {
			t.Fatalf("err = %v, want *LimitExceededError{Limit: MaxWallClock}", err)
		}
	})
}
