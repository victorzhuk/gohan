package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

const (
	outputTenant  = "t-a"
	outputSubject = "u1"
)

// OutputsStore is the OutputStore port plus the claim-cascade and subject
// erasure surfaces the blob lifecycle depends on.
type OutputsStore interface {
	Put(ctx context.Context, ri types.RunInfo, content []types.Block) (string, error)
	Get(ctx context.Context, ref string) ([]byte, error)
	DeleteSessionDependents(ctx context.Context, sessionID string) error
	EraseSubject(ctx context.Context, tenant, subject string) (int, error)
}

// OutputsFactory returns a fresh store and a hook that places a session
// under a legal hold, the way the session log exposes held sessions.
type OutputsFactory func(t *testing.T) (OutputsStore, func(sessionID string, held bool))

func outputRunInfo(sessionID string) types.RunInfo {
	return types.RunInfo{
		SessionID: sessionID,
		Principal: types.Principal{Tenant: outputTenant, Subject: outputSubject},
	}
}

func outputBlocks(text string) []types.Block {
	return []types.Block{types.Text{Text: text}}
}

// Outputs runs the shared output lifecycle suite: equal content lands on
// one ref, the ref lives until its last claim drops, and subject erasure
// keeps a held session's claim and bytes.
func Outputs(t *testing.T, newOutputs OutputsFactory) {
	t.Run("outputs.last-claim-session-delete", func(t *testing.T) {
		ctx := context.Background()
		s, _ := newOutputs(t)
		ref, err := s.Put(ctx, outputRunInfo("s1"), outputBlocks("shared"))
		if err != nil {
			t.Fatalf("Put s1: %v", err)
		}
		sameRef, err := s.Put(ctx, outputRunInfo("s2"), outputBlocks("shared"))
		if err != nil {
			t.Fatalf("Put s2: %v", err)
		}
		if sameRef != ref {
			t.Fatalf("equal content refs = %q and %q, want one ref", ref, sameRef)
		}
		if err := s.DeleteSessionDependents(ctx, "s1"); err != nil {
			t.Fatalf("DeleteSessionDependents(s1): %v", err)
		}
		if _, err := s.Get(ctx, ref); err != nil {
			t.Fatalf("Get after first claim drop: %v", err)
		}
		if err := s.DeleteSessionDependents(ctx, "s2"); err != nil {
			t.Fatalf("DeleteSessionDependents(s2): %v", err)
		}
		if _, err := s.Get(ctx, ref); !errors.Is(err, stores.ErrOutputNotFound) {
			t.Fatalf("Get after last claim drop = %v, want ErrOutputNotFound", err)
		}
	})

	t.Run("outputs.last-claim-subject-erasure-held", func(t *testing.T) {
		ctx := context.Background()
		s, setHeld := newOutputs(t)
		ref, err := s.Put(ctx, outputRunInfo("s-held"), outputBlocks("held-bytes"))
		if err != nil {
			t.Fatalf("Put s-held: %v", err)
		}
		if _, err := s.Put(ctx, outputRunInfo("s-free"), outputBlocks("held-bytes")); err != nil {
			t.Fatalf("Put s-free: %v", err)
		}
		setHeld("s-held", true)

		removed, err := s.EraseSubject(ctx, outputTenant, outputSubject)
		if err != nil {
			t.Fatalf("EraseSubject with held session: %v", err)
		}
		if removed != 0 {
			t.Fatalf("EraseSubject removed %d refs while a held claim remains, want 0", removed)
		}
		kept, err := s.Get(ctx, ref)
		if err != nil {
			t.Fatalf("held claim lost its bytes: %v", err)
		}
		if len(kept) == 0 {
			t.Fatal("held ref returned empty bytes")
		}

		setHeld("s-held", false)
		removed, err = s.EraseSubject(ctx, outputTenant, outputSubject)
		if err != nil {
			t.Fatalf("EraseSubject after hold release: %v", err)
		}
		if removed != 1 {
			t.Fatalf("EraseSubject after hold release removed %d refs, want 1", removed)
		}
		if _, err := s.Get(ctx, ref); !errors.Is(err, stores.ErrOutputNotFound) {
			t.Fatalf("Get after last claim erased = %v, want ErrOutputNotFound", err)
		}
	})

	t.Run("outputs.shared-ref-survives-other-subject-erase", func(t *testing.T) {
		ctx := context.Background()
		s, _ := newOutputs(t)
		ref, err := s.Put(ctx, outputRunInfo("s-mine"), outputBlocks("cross-subject"))
		if err != nil {
			t.Fatalf("Put mine: %v", err)
		}
		other := outputRunInfo("s-theirs")
		other.Principal.Subject = "u2"
		if _, err := s.Put(ctx, other, outputBlocks("cross-subject")); err != nil {
			t.Fatalf("Put theirs: %v", err)
		}
		removed, err := s.EraseSubject(ctx, outputTenant, outputSubject)
		if err != nil {
			t.Fatalf("EraseSubject mine: %v", err)
		}
		if removed != 0 {
			t.Fatalf("EraseSubject mine removed %d refs while another subject claims it, want 0", removed)
		}
		got, err := s.Get(ctx, ref)
		if err != nil {
			t.Fatalf("Get after other subject still claims: %v", err)
		}
		if len(got) == 0 {
			t.Fatal("shared ref returned no bytes")
		}
		removed, err = s.EraseSubject(ctx, outputTenant, "u2")
		if err != nil {
			t.Fatalf("EraseSubject theirs: %v", err)
		}
		if removed != 1 {
			t.Fatalf("EraseSubject theirs removed %d refs, want 1", removed)
		}
		if _, err := s.Get(ctx, ref); !errors.Is(err, stores.ErrOutputNotFound) {
			t.Fatalf("Get after both subjects erased = %v, want ErrOutputNotFound", err)
		}
	})
}
