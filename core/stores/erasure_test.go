package stores

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestSessionErasureRecord(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	ctx := types.WithPrincipal(context.Background(), owner)
	s := NewMemorySessionLog(WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return types.PrincipalFrom(ctx)
	}))
	seed := func(id, ref string) {
		t.Helper()
		if _, err := s.Append(ctx, id, 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{Blob: types.Blob{Ref: ref}},
		}}); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	seed("s1", "b1")
	seed("s2", "b2")
	archived := true
	if err := s.UpdateSession(ctx, "s2", SessionPatch{Archived: &archived}); err != nil {
		t.Fatalf("archive s2: %v", err)
	}

	first, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("erase: %v", err)
	}
	if !slices.Equal(first.Deleted, []string{"s1", "s2"}) || !slices.Equal(first.BlobRefs, []string{"b1", "b2"}) {
		t.Fatalf("first = %+v, want deleted [s1 s2] with refs [b1 b2] covering the archived session", first)
	}
	second, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("second erase: %v", err)
	}
	if !slices.Equal(second.Deleted, first.Deleted) || !slices.Equal(second.BlobRefs, first.BlobRefs) {
		t.Fatalf("second = %+v, want the pending record replayed (%+v)", second, first)
	}

	// One batch completing only its own ids must not clear the record
	// another interrupted batch still owes: s1 finishes, s2 stays pending
	// for its id-keyed erasure.
	if err := s.CompleteErasure(ctx, "t-a", "u1", []string{"s1"}); err != nil {
		t.Fatalf("complete s1: %v", err)
	}
	third, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("third erase: %v", err)
	}
	if !slices.Equal(third.Deleted, []string{"s2"}) || !slices.Equal(third.BlobRefs, []string{"b2"}) {
		t.Fatalf("third = %+v, want only s2 still pending with [b2]", third)
	}
	if err := s.CompleteErasure(ctx, "t-a", "u1", third.Deleted); err != nil {
		t.Fatalf("complete s2: %v", err)
	}
	fourth, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("fourth erase: %v", err)
	}
	if len(fourth.Deleted) != 0 || len(fourth.BlobRefs) != 0 {
		t.Fatalf("fourth = %+v, want the record fully cleared", fourth)
	}
	// Completing unknown ids changes nothing.
	if err := s.CompleteErasure(ctx, "t-a", "u1", []string{"unknown"}); err != nil {
		t.Fatalf("complete unknown: %v", err)
	}
}

func TestErasureGenerationFenced(t *testing.T) {
	t.Run("redaction.erasure-generation-fenced", func(t *testing.T) {
		owner := types.Principal{Tenant: "t-a", Subject: "u1"}
		ctx := types.WithPrincipal(context.Background(), owner)
		audit := &failOnceAudit{AuditLog: NewMemoryAuditLog()}
		s := NewMemorySessionLog(WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
			return types.PrincipalFrom(ctx)
		}), WithSessionAudit(audit))
		seed := func(id, ref string) {
			t.Helper()
			if _, err := s.Append(ctx, id, 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{
				types.Image{Blob: types.Blob{Ref: ref}},
			}}); err != nil {
				t.Fatalf("append %s: %v", id, err)
			}
		}
		seed("s1", "b1")
		first, gen1, err := s.EraseSessionsWithGeneration(ctx, "t-a", "u1")
		if err != nil {
			t.Fatalf("first erase: %v", err)
		}
		if !slices.Equal(first.Deleted, []string{"s1"}) || gen1 == "" {
			t.Fatalf("first = %+v, generation = %q, want s1 with a generation", first, gen1)
		}

		seed("s1", "b2")
		audit.armed = true
		second, _, err := s.EraseSessionsWithGeneration(ctx, "t-a", "u1")
		if err == nil || !strings.Contains(err.Error(), "audit erasure for session s1") {
			t.Fatalf("second erase err = %v, want the failed audit of s1", err)
		}
		if len(second.Deleted) != 0 {
			t.Fatalf("second = %+v, want an empty report when the audit fails", second)
		}

		if err := s.CompleteErasureIf(ctx, "t-a", "u1", gen1, []string{"s1"}); err != nil {
			t.Fatalf("stale completion: %v", err)
		}
		third, gen3, err := s.EraseSessionsWithGeneration(ctx, "t-a", "u1")
		if err != nil {
			t.Fatalf("third erase: %v", err)
		}
		if !slices.Equal(third.Deleted, []string{"s1"}) || !slices.Equal(third.BlobRefs, []string{"b1", "b2"}) {
			t.Fatalf("third = %+v, want s1 pending with both refs [b1 b2] after the failed attempt and stale completion", third)
		}
		if gen3 == "" || gen3 == gen1 {
			t.Fatalf("third generation = %q, want a fresh non-empty generation", gen3)
		}

		if err := s.CompleteErasureIf(ctx, "t-a", "u1", gen1, third.Deleted); err != nil {
			t.Fatalf("superseded completion: %v", err)
		}
		fourth, gen4, err := s.EraseSessionsWithGeneration(ctx, "t-a", "u1")
		if err != nil {
			t.Fatalf("fourth erase: %v", err)
		}
		if !slices.Equal(fourth.Deleted, []string{"s1"}) || !slices.Equal(fourth.BlobRefs, []string{"b1", "b2"}) {
			t.Fatalf("fourth = %+v, want s1 with both refs after the superseded completion", fourth)
		}
		if gen4 == "" || gen4 == gen3 {
			t.Fatalf("fourth generation = %q, want a fresh non-empty generation", gen4)
		}
		if err := s.CompleteErasureIf(ctx, "t-a", "u1", gen3, fourth.Deleted); err != nil {
			t.Fatalf("superseded completion: %v", err)
		}
		fifth, gen5, err := s.EraseSessionsWithGeneration(ctx, "t-a", "u1")
		if err != nil {
			t.Fatalf("fifth erase: %v", err)
		}
		if !slices.Contains(fifth.Deleted, "s1") {
			t.Fatalf("fifth = %+v, want s1 still pending after the superseded completion", fifth)
		}
		if err := s.CompleteErasureIf(ctx, "t-a", "u1", gen5, fifth.Deleted); err != nil {
			t.Fatalf("current completion: %v", err)
		}
		sixth, _, err := s.EraseSessionsWithGeneration(ctx, "t-a", "u1")
		if err != nil {
			t.Fatalf("sixth erase: %v", err)
		}
		if len(sixth.Deleted) != 0 {
			t.Fatalf("sixth = %+v, want the record cleared after the current completion", sixth)
		}
	})
}

// failOnceAudit refuses the first Append after it is armed and passes every
// later record through, so a test can cut one erasure at its audit.
type failOnceAudit struct {
	AuditLog
	armed bool
}

func (a *failOnceAudit) Append(ctx context.Context, r AuditRecord) error {
	if a.armed {
		a.armed = false
		return errors.New("audit down")
	}
	return a.AuditLog.Append(ctx, r)
}

func TestSessionErasureResumesAfterAuditFailure(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1", Scopes: []string{types.ScopeSessionHold}}
	ctx := types.WithPrincipal(context.Background(), owner)
	audit := &failOnceAudit{AuditLog: NewMemoryAuditLog()}
	s := NewMemorySessionLog(WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return types.PrincipalFrom(ctx)
	}), WithSessionAudit(audit))
	seed := func(id, ref string) {
		t.Helper()
		if _, err := s.Append(ctx, id, 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{Blob: types.Blob{Ref: ref}},
		}}); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	seed("s1", "b1")
	seed("s2", "b2")
	hold := "legal"
	if err := s.UpdateSession(ctx, "s2", SessionPatch{Hold: &hold}); err != nil {
		t.Fatalf("hold s2: %v", err)
	}

	audit.armed = true
	first, err := s.EraseSessions(ctx, "t-a", "u1")
	if err == nil || !strings.Contains(err.Error(), "audit erasure for session s1") {
		t.Fatalf("first erase err = %v, want the failed erasure audit of s1", err)
	}
	if len(first.Deleted) != 0 || len(first.Held) != 0 || len(first.BlobRefs) != 0 {
		t.Fatalf("first = %+v, want an empty report when the audit fails", first)
	}

	second, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("retry erase: %v", err)
	}
	if !slices.Equal(second.Deleted, []string{"s1"}) || !slices.Equal(second.BlobRefs, []string{"b1"}) {
		t.Fatalf("retry = %+v, want only the removed s1 with [b1]", second)
	}
	if !slices.Equal(second.Held, []string{"s2"}) {
		t.Fatalf("retry held = %v, want [s2]", second.Held)
	}
}

func TestRedactionBatchSkipsCorruptMap(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryRedactionMaps()
	if err := s.Put(ctx, "t-a", "sGood", types.RedactionMap{Entries: map[string]types.Entity{
		"tok-a": {}, "tok-b": {},
	}}); err != nil {
		t.Fatalf("put: %v", err)
	}
	s.maps[redactionMapKey{tenant: "t-a", session: "sBad"}] = []byte("{not json")

	n, err := s.EraseSessions(ctx, "t-a", []string{"sBad", "sGood"})
	if err != nil {
		t.Fatalf("batch erase: %v", err)
	}
	if n != 2 {
		t.Fatalf("count = %d, want 2 from the valid map only", n)
	}
	for _, id := range []string{"sBad", "sGood"} {
		if _, err := s.Get(ctx, "t-a", id); !errors.Is(err, ErrRedactionMapNotFound) {
			t.Fatalf("get %s after erase: err = %v, want %v", id, err, ErrRedactionMapNotFound)
		}
	}
}

func TestMemoryRunsEraseRecord(t *testing.T) {
	t.Run("stores.run-erasure-record", func(t *testing.T) {
		ctx := context.Background()
		runs := NewMemoryRuns()
		seed := func(sessionID, runID string) {
			t.Helper()
			lease, err := runs.Start(ctx, Run{SessionID: sessionID, RunID: runID, RootRunID: runID}, LeaseTTL)
			if err != nil {
				t.Fatalf("seed run %s: %v", runID, err)
			}
			if err := runs.Finish(ctx, lease, Finished, nil, ""); err != nil {
				t.Fatalf("finish run %s: %v", runID, err)
			}
		}
		seed("s1", "r1")
		seed("s1", "r2")
		seed("s2", "r3")

		first, err := runs.EraseSessions(ctx, []string{"s1"})
		if err != nil {
			t.Fatalf("erase s1: %v", err)
		}
		if !slices.Equal(first, []string{"r1", "r2"}) {
			t.Fatalf("first = %v, want every run of s1 [r1 r2]", first)
		}
		again, err := runs.EraseSessions(ctx, []string{"s1"})
		if err != nil {
			t.Fatalf("second erase: %v", err)
		}
		if !slices.Equal(again, first) {
			t.Fatalf("second = %v, want the pending record replayed %v", again, first)
		}
		if err := runs.CompleteRunErasure(ctx, []string{"r1"}); err != nil {
			t.Fatalf("complete r1: %v", err)
		}
		third, err := runs.EraseSessions(ctx, []string{"s1"})
		if err != nil {
			t.Fatalf("third erase: %v", err)
		}
		if !slices.Equal(third, []string{"r2"}) {
			t.Fatalf("third = %v, want only the uncompleted [r2]", third)
		}
		if err := runs.CompleteRunErasure(ctx, third); err != nil {
			t.Fatalf("complete r2: %v", err)
		}
		fourth, err := runs.EraseSessions(ctx, []string{"s1"})
		if err != nil {
			t.Fatalf("fourth erase: %v", err)
		}
		if len(fourth) != 0 {
			t.Fatalf("fourth = %v, want the record fully cleared", fourth)
		}
		fifth, err := runs.EraseSessions(ctx, []string{"s2"})
		if err != nil {
			t.Fatalf("erase s2: %v", err)
		}
		if !slices.Equal(fifth, []string{"r3"}) {
			t.Fatalf("fifth = %v, want [r3]", fifth)
		}
	})

	t.Run("operation-index-cleared", func(t *testing.T) {
		ctx := context.Background()
		runs := NewMemoryRuns()
		lease, err := runs.Start(ctx, Run{SessionID: "s1", RunID: "r1", RootRunID: "r1", OperationID: "op-1"}, LeaseTTL)
		if err != nil {
			t.Fatalf("seed run: %v", err)
		}
		if err := runs.Finish(ctx, lease, Finished, nil, ""); err != nil {
			t.Fatalf("finish run: %v", err)
		}
		if _, err := runs.EraseSessions(ctx, []string{"s1"}); err != nil {
			t.Fatalf("erase s1: %v", err)
		}
		if _, err := runs.ByOperation(ctx, "", "op-1"); !errors.Is(err, ErrRunNotFound) {
			t.Fatalf("by operation after erase: err = %v, want %v", err, ErrRunNotFound)
		}
	})
}

// cascadeEntries records which cascade entry a dependent store saw.
type cascadeEntries struct {
	erased  []string
	deleted []string
	copied  [][2]string
}

func (s *cascadeEntries) EraseSessionDependents(_ context.Context, sessionID string) error {
	s.erased = append(s.erased, sessionID)
	return nil
}

func (s *cascadeEntries) DeleteSessionDependents(_ context.Context, sessionID string) error {
	s.deleted = append(s.deleted, sessionID)
	return nil
}

func (s *cascadeEntries) CopySessionDependents(_ context.Context, from, to string) error {
	s.copied = append(s.copied, [2]string{from, to})
	return nil
}

// deleteOnlyEntries implements SessionDependent without the erasure entry.
type deleteOnlyEntries struct {
	deleted []string
}

func (s *deleteOnlyEntries) DeleteSessionDependents(_ context.Context, sessionID string) error {
	s.deleted = append(s.deleted, sessionID)
	return nil
}

func (s *deleteOnlyEntries) CopySessionDependents(_ context.Context, _, _ string) error {
	return nil
}

func TestSessionErasureCascadeEntries(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	other := types.Principal{Tenant: "t-a", Subject: "u2"}
	ctx := types.WithPrincipal(context.Background(), owner)
	otherCtx := types.WithPrincipal(context.Background(), other)
	both := &cascadeEntries{}
	plain := &deleteOnlyEntries{}
	s := NewMemorySessionLog(WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return types.PrincipalFrom(ctx)
	}), WithSessionDependents(both, plain))
	seed := func(pctx context.Context, id string) {
		t.Helper()
		if _, err := s.Append(pctx, id, 0, types.Message{Role: types.RoleUser}); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
	link := func(parent, kid string) {
		t.Helper()
		if err := s.Link(ctx, parent, kid, SessionChild); err != nil {
			t.Fatalf("link %s: %v", kid, err)
		}
	}
	seed(ctx, "p")
	seed(otherCtx, "kid")
	link("p", "kid")

	if _, err := s.EraseSessions(ctx, "t-a", "u1"); err != nil {
		t.Fatalf("erase: %v", err)
	}
	// Only the session the erasure names runs the erasure entry; the
	// cross-owner child removed under p keeps the ordinary entry, with
	// every dependent.
	if !slices.Equal(both.erased, []string{"p"}) {
		t.Fatalf("erasure entries = %v, want [p]", both.erased)
	}
	if !slices.Equal(both.deleted, []string{"kid"}) {
		t.Fatalf("ordinary entries = %v, want [kid]", both.deleted)
	}
	if !slices.Equal(plain.deleted, []string{"kid", "p"}) {
		t.Fatalf("delete-only dependent saw %v, want [kid p]", plain.deleted)
	}

	seed(ctx, "p2")
	seed(otherCtx, "kid2")
	link("p2", "kid2")
	if err := s.Delete(ctx, "p2"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if !slices.Equal(both.erased, []string{"p"}) {
		t.Fatalf("delete wrote an erasure entry: %v", both.erased)
	}
	if !slices.Equal(both.deleted, []string{"kid", "kid2", "p2"}) {
		t.Fatalf("ordinary entries = %v, want [kid kid2 p2]", both.deleted)
	}
	if !slices.Equal(plain.deleted, []string{"kid", "p", "kid2", "p2"}) {
		t.Fatalf("delete-only dependent saw %v, want [kid p kid2 p2]", plain.deleted)
	}
}

// linkedChildSeeds builds a same-owner parent with a linked child, each
// holding one history blob ref.
func linkedChildSeeds(t *testing.T, s *MemorySessionLog, ctx context.Context) {
	t.Helper()
	seed := func(id, ref string) {
		t.Helper()
		if _, err := s.Append(ctx, id, 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{Blob: types.Blob{Ref: ref}},
		}}); err != nil {
			t.Fatalf("append %s: %v", id, err)
		}
	}
	seed("p1", "bp")
	seed("q1", "bq")
	if err := s.Link(ctx, "p1", "q1", SessionChild); err != nil {
		t.Fatalf("link q1: %v", err)
	}
}

func TestSessionErasureResumesAfterChildFailure(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	ctx := types.WithPrincipal(context.Background(), owner)
	audit := &failOnceAudit{AuditLog: NewMemoryAuditLog()}
	s := NewMemorySessionLog(WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return types.PrincipalFrom(ctx)
	}), WithSessionAudit(audit))
	linkedChildSeeds(t, s, ctx)

	// The audit fails for the parent after its cascade already removed the
	// child, so the retry must name both removed sessions and their refs.
	audit.armed = true
	first, err := s.EraseSessions(ctx, "t-a", "u1")
	if err == nil || !strings.Contains(err.Error(), "audit erasure for session p1") {
		t.Fatalf("first erase err = %v, want the failed erasure audit of p1", err)
	}
	if len(first.Deleted) != 0 || len(first.Held) != 0 || len(first.BlobRefs) != 0 {
		t.Fatalf("first = %+v, want an empty report when the audit fails", first)
	}

	second, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("retry erase: %v", err)
	}
	if !slices.Equal(second.Deleted, []string{"p1", "q1"}) || !slices.Equal(second.BlobRefs, []string{"bp", "bq"}) {
		t.Fatalf("retry = %+v, want the parent and the cascaded child with both refs", second)
	}
	if err := s.CompleteErasure(ctx, "t-a", "u1", second.Deleted); err != nil {
		t.Fatalf("complete: %v", err)
	}
	third, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("third erase: %v", err)
	}
	if len(third.Deleted) != 0 || len(third.BlobRefs) != 0 {
		t.Fatalf("third = %+v, want the record fully cleared", third)
	}
}

func TestSessionErasureExcludesCrossOwnerChild(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	other := types.Principal{Tenant: "t-a", Subject: "u2"}
	ctx := types.WithPrincipal(context.Background(), owner)
	otherCtx := types.WithPrincipal(context.Background(), other)
	s := NewMemorySessionLog(WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return types.PrincipalFrom(ctx)
	}))
	if _, err := s.Append(ctx, "p", 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("seed p: %v", err)
	}
	if _, err := s.Append(otherCtx, "kid", 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("seed kid: %v", err)
	}
	if err := s.Link(ctx, "p", "kid", SessionChild); err != nil {
		t.Fatalf("link kid: %v", err)
	}

	first, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("erase: %v", err)
	}
	if !slices.Equal(first.Deleted, []string{"p"}) {
		t.Fatalf("first = %+v, want only the named parent; the cascade-only child leaves no record", first)
	}
	second, err := s.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("second erase: %v", err)
	}
	if !slices.Equal(second.Deleted, first.Deleted) {
		t.Fatalf("second = %+v, want the record replayed (%+v)", second, first)
	}
	// The child went with the parent's cascade in the first call and left
	// no record, so the child's own owner has nothing to erase.
	third, err := s.EraseSessions(otherCtx, "t-a", "u2")
	if err != nil {
		t.Fatalf("erase the child's owner: %v", err)
	}
	if len(third.Deleted) != 0 {
		t.Fatalf("child owner erase = %+v, want nothing left", third)
	}
}

func TestSessionErasurePreflightCoversNamedSessions(t *testing.T) {
	owner := types.Principal{Tenant: "t-a", Subject: "u1"}
	other := types.Principal{Tenant: "t-a", Subject: "u2"}
	ctx := types.WithPrincipal(context.Background(), owner)
	otherCtx := types.WithPrincipal(context.Background(), other)
	corrupt := func(t *testing.T, s *MemorySessionLog, id string) {
		t.Helper()
		if err := s.SeedRecord(ctx, "session/"+id+"/message/0", RecordEnvelope{Shape: "Message", SchemaVersion: 99}); err != nil {
			t.Fatalf("corrupt %s: %v", id, err)
		}
	}

	// A corrupt named history refuses the erasure before the first
	// removal, leaving every session untouched.
	s := NewMemorySessionLog(WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return types.PrincipalFrom(ctx)
	}))
	linkedChildSeeds(t, s, ctx)
	corrupt(t, s, "p1")
	if _, err := s.EraseSessions(ctx, "t-a", "u1"); err == nil || !strings.Contains(err.Error(), "erase session p1") {
		t.Fatalf("erase err = %v, want the corrupted named session refusing the erasure", err)
	}
	if _, err := s.Meta(ctx, "p1"); err != nil {
		t.Fatalf("meta p1 after refusal: %v", err)
	}
	if _, err := s.Meta(ctx, "q1"); err != nil {
		t.Fatalf("meta q1 after refusal: %v", err)
	}

	// A corrupt cascade-only child is outside the named preflight: the
	// erasure removes the parent and takes the child without decoding it.
	c := NewMemorySessionLog(WithSessionPrincipals(func(ctx context.Context) (types.Principal, bool) {
		return types.PrincipalFrom(ctx)
	}))
	if _, err := c.Append(ctx, "p", 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("seed p: %v", err)
	}
	if _, err := c.Append(otherCtx, "kid", 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("seed kid: %v", err)
	}
	if err := c.Link(ctx, "p", "kid", SessionChild); err != nil {
		t.Fatalf("link kid: %v", err)
	}
	corrupt(t, c, "kid")
	out, err := c.EraseSessions(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("erase err = %v, want the corrupted cascade-only child outside the named preflight", err)
	}
	if !slices.Equal(out.Deleted, []string{"p"}) {
		t.Fatalf("out = %+v, want only the named parent", out)
	}
	if _, err := c.Meta(ctx, "p"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("meta p after erase: err = %v, want %v", err, ErrSessionNotFound)
	}
	if _, err := c.Meta(ctx, "kid"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("meta kid after erase: err = %v, want %v", err, ErrSessionNotFound)
	}
}
