package gohan

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// registryEntry reports whether the stack-keyed registries still hold an
// entry for the stack.
func registryEntry(s *Stack) (inFlight, state bool) {
	inflightMu.Lock()
	_, inFlight = inflights[s]
	inflightMu.Unlock()
	shutdownMu.Lock()
	_, state = shutdownStates[s]
	shutdownMu.Unlock()
	return inFlight, state
}

func TestCloseStack(t *testing.T) {
	ctx := context.Background()

	t.Run("runtime.close-releases-stack-state", func(t *testing.T) {
		s, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if err := s.Shutdown(ctx); err != nil {
			t.Fatalf("shutdown: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		if inFlight, state := registryEntry(s); inFlight || state {
			t.Fatalf("entries after close: in-flight=%t shutdown=%t, want none", inFlight, state)
		}
		if err := s.beginRun("r-late", NewPreemptor()); !errors.Is(err, types.ErrShuttingDown) {
			t.Fatalf("beginRun after close: %v, want ErrShuttingDown", err)
		}
		if s.Ready() {
			t.Fatal("Ready = true after close, want false")
		}
		if err := s.Shutdown(ctx); err != nil {
			t.Fatalf("shutdown after close: %v, want nil", err)
		}
		if inFlight, state := registryEntry(s); inFlight || state {
			t.Fatal("close state recreated after shutdown refusal")
		}
		if err := s.Close(); err != nil {
			t.Fatalf("second close: %v, want nil", err)
		}
		s2, err := testBuild()
		if err != nil {
			t.Fatalf("rebuild: %v", err)
		}
		pre := NewPreemptor()
		if err := s2.beginRun("r-fresh", pre); err != nil {
			t.Fatalf("beginRun on rebuilt stack: %v", err)
		}
		s2.endRun("r-fresh", pre)
		if err := s2.Shutdown(ctx); err != nil {
			t.Fatalf("rebuild shutdown: %v", err)
		}
		if err := s2.Close(); err != nil {
			t.Fatalf("rebuild close: %v", err)
		}
	})

	t.Run("runtime.close-refuses-incomplete", func(t *testing.T) {
		s, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		if err := s.Close(); !errors.Is(err, ErrNotShutDown) {
			t.Fatalf("close before shutdown: %v, want ErrNotShutDown", err)
		}
		if inFlight, state := registryEntry(s); inFlight || state {
			t.Fatal("refused close created registry entries")
		}

		land := make(chan struct{})
		release := make(chan struct{})
		defer close(release)
		armed, err := driveRun(t, s, "r1", land, release)
		if err != nil {
			t.Fatalf("begin run: %v", err)
		}
		shutdownErr := make(chan error, 1)
		go func() { shutdownErr <- s.Shutdown(ctx) }()
		select {
		case <-armed:
		case <-time.After(2 * time.Second):
			close(land)
			t.Fatal("preemption request never armed")
		}
		if err := s.Close(); !errors.Is(err, ErrNotShutDown) {
			close(land)
			t.Fatalf("close during shutdown: %v, want ErrNotShutDown", err)
		}
		close(land)
		if err := <-shutdownErr; err != nil {
			t.Fatalf("shutdown: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("close after shutdown: %v, want nil", err)
		}

		stuck, err := testBuild()
		if err != nil {
			t.Fatalf("build: %v", err)
		}
		stuckRelease := make(chan struct{})
		defer close(stuckRelease)
		if _, err := driveRun(t, stuck, "stuck", make(chan struct{}), stuckRelease); err != nil {
			t.Fatalf("begin run: %v", err)
		}
		gctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
		defer cancel()
		err = stuck.Shutdown(gctx)
		var inc *ShutdownIncomplete
		if !errors.As(err, &inc) {
			t.Fatalf("shutdown: %v, want *ShutdownIncomplete", err)
		}
		if err := stuck.Close(); !errors.Is(err, ErrNotShutDown) {
			t.Fatalf("close after incomplete shutdown: %v, want ErrNotShutDown", err)
		}
		inflightMu.Lock()
		f, ok := inflights[stuck]
		inflightMu.Unlock()
		if !ok {
			t.Fatal("in-flight registry released after refused close")
		}
		f.mu.Lock()
		_, tracked := f.runs["stuck"]
		f.mu.Unlock()
		if !tracked {
			t.Fatal("incomplete run no longer tracked")
		}
		shutdownMu.Lock()
		_, ok = shutdownStates[stuck]
		shutdownMu.Unlock()
		if !ok {
			t.Fatal("shutdown state released after refused close")
		}
	})
}
