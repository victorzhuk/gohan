package sandbox

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// coordWorkspace is one opened workspace carrying its resource identity.
type coordWorkspace struct {
	fakeWorkspace
	resource         types.WorkspaceRef
	snapshotRef      types.WorkspaceRef
	closeCtxErr      error
	closeHasDeadline bool
}

func (w *coordWorkspace) Close(ctx context.Context) error {
	w.closes++
	w.closeCtxErr = ctx.Err()
	_, w.closeHasDeadline = ctx.Deadline()
	return w.closeErr
}

func (w *coordWorkspace) ResourceRef() types.WorkspaceRef { return w.resource }

func (w *coordWorkspace) Snapshot(context.Context) (types.WorkspaceRef, error) {
	return w.snapshotRef, nil
}

func ownerA(gen uint64) types.WorkspaceOwner {
	return types.WorkspaceOwner{RunID: "run-1", LeaseGeneration: gen}
}

// coordSandbox opens a fresh workspace per call and closes by resource
// identity, so the coordinator's sweep path is observable.
type coordSandbox struct {
	mu       sync.Mutex
	opens    int
	refs     []types.WorkspaceRef
	ws       []*coordWorkspace
	openErr  error
	closeErr error
	closed   map[types.WorkspaceRef]int
}

func (s *coordSandbox) Open(_ context.Context, ref types.WorkspaceRef, _ types.SandboxPolicy) (types.Workspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.openErr != nil {
		return nil, s.openErr
	}
	s.opens++
	s.refs = append(s.refs, ref)
	w := &coordWorkspace{resource: types.WorkspaceRef("res-" + string(rune('a'+s.opens-1)))}
	w.snapshotRef = types.WorkspaceRef("snap-" + string(rune('a'+s.opens-1)))
	s.ws = append(s.ws, w)
	return w, nil
}

func (s *coordSandbox) Enumerate(context.Context) ([]types.WorkspaceRef, error) {
	return nil, nil
}

func (s *coordSandbox) CloseByRef(_ context.Context, ref types.WorkspaceRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closeErr != nil {
		return s.closeErr
	}
	if s.closed == nil {
		s.closed = make(map[types.WorkspaceRef]int)
	}
	s.closed[ref]++
	return nil
}

// metaFake holds the durable workspace pointer and the cleanup records in
// memory under the same atomic refusal rules the stores keep.
type metaFake struct {
	mu       sync.Mutex
	meta     map[string]stores.WorkspaceMeta
	cleanups []stores.WorkspaceCleanupRecord
	claims   map[string]bool
	live     map[string]bool

	active   map[types.WorkspaceOwner]bool
	setErr   error
	recorded []stores.WorkspaceCleanupRecord
	aborts   int
	validate func(sessionID string, owner types.WorkspaceOwner) error

	completeErr         error
	onClaim             func()
	completeCtxErr      error
	completeHasDeadline bool
	abortCtxErr         error
	abortHasDeadline    bool
}

func newMetaFake(live ...types.WorkspaceOwner) *metaFake {
	f := &metaFake{
		meta:     make(map[string]stores.WorkspaceMeta),
		claims:   make(map[string]bool),
		live:     make(map[string]bool),
		active:   make(map[types.WorkspaceOwner]bool),
		validate: func(string, types.WorkspaceOwner) error { return nil },
	}
	for _, o := range live {
		f.active[o] = true
	}
	return f
}

func (f *metaFake) WorkspaceMeta(_ context.Context, sessionID string) (stores.WorkspaceMeta, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.meta[sessionID]
	return m, ok, nil
}

func (f *metaFake) SetWorkspaceMeta(_ context.Context, sessionID string, expectedGeneration int64, m stores.WorkspaceMeta) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return 0, f.setErr
	}
	stored, ok := f.meta[sessionID]
	if ok && stored.Generation != expectedGeneration {
		return 0, types.ErrVersionConflict
	}
	if !ok && expectedGeneration != 0 {
		return 0, types.ErrVersionConflict
	}
	stored.Ref = m.Ref
	stored.Owner = m.Owner
	stored.Generation = expectedGeneration + 1
	f.meta[sessionID] = stored
	return stored.Generation, nil
}

func (f *metaFake) ImportWorkspaceMeta(_ context.Context, sessionID string, owner types.WorkspaceOwner, legacy types.WorkspaceSnapshot) (types.WorkspaceSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.meta[sessionID]; ok {
		return types.WorkspaceSnapshot{}, types.ErrVersionConflict
	}
	f.meta[sessionID] = stores.WorkspaceMeta{Ref: legacy.Ref, Generation: 1, Owner: owner}
	return types.WorkspaceSnapshot{Ref: legacy.Ref, Generation: 1}, nil
}

func (f *metaFake) RecordWorkspaceCleanup(_ context.Context, sessionID string, owner types.WorkspaceOwner, ref types.WorkspaceRef) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.active[owner] {
		return types.ErrRunNotActive
	}
	rec := stores.WorkspaceCleanupRecord{SessionID: sessionID, Owner: owner, ResourceRef: ref}
	f.cleanups = append(f.cleanups, rec)
	f.recorded = append(f.recorded, rec)
	return nil
}

func (f *metaFake) ValidateWorkspaceAcquire(ctx context.Context, sessionID string, owner types.WorkspaceOwner) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.validate(sessionID, owner); err != nil {
		return err
	}
	if !f.active[owner] {
		return types.ErrRunNotActive
	}
	if f.claims[sessionID] {
		return types.ErrRunNotActive
	}
	return nil
}

func (f *metaFake) CleanupCandidates(_ context.Context, limit int) ([]stores.WorkspaceCleanupRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if limit <= 0 {
		return nil, types.ErrInputInvalid
	}
	if len(f.cleanups) <= limit {
		return append([]stores.WorkspaceCleanupRecord(nil), f.cleanups...), nil
	}
	return append([]stores.WorkspaceCleanupRecord(nil), f.cleanups[:limit]...), nil
}

func (f *metaFake) claimKey(rec stores.WorkspaceCleanupRecord) string {
	return rec.SessionID + "\x00" + rec.Owner.RunID + "\x00" + string(rec.ResourceRef)
}

func (f *metaFake) ClaimWorkspaceCleanup(_ context.Context, rec stores.WorkspaceCleanupRecord) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	found := false
	for _, got := range f.cleanups {
		if got == rec {
			found = true
			break
		}
	}
	if !found || f.live[rec.SessionID] || f.claims[f.claimKey(rec)] {
		return false, nil
	}
	f.claims[f.claimKey(rec)] = true
	if f.onClaim != nil {
		f.onClaim()
	}
	return true, nil
}

func (f *metaFake) CompleteWorkspaceCleanup(ctx context.Context, rec stores.WorkspaceCleanupRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completeCtxErr = ctx.Err()
	_, f.completeHasDeadline = ctx.Deadline()
	if f.completeErr != nil {
		return f.completeErr
	}
	for i, got := range f.cleanups {
		if got == rec {
			f.cleanups = append(f.cleanups[:i], f.cleanups[i+1:]...)
			break
		}
	}
	delete(f.claims, f.claimKey(rec))
	return nil
}

func (f *metaFake) AbortWorkspaceCleanup(ctx context.Context, rec stores.WorkspaceCleanupRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.aborts++
	f.abortCtxErr = ctx.Err()
	_, f.abortHasDeadline = ctx.Deadline()
	delete(f.claims, f.claimKey(rec))
	return nil
}

func newCoord(t *testing.T, sb types.Sandbox, meta *metaFake) *Handles {
	t.Helper()
	h, err := NewHandles(sb, types.SandboxPolicy{Lifecycle: types.PerCall}, meta, WithCleanupStore(meta))
	if err != nil {
		t.Fatalf("NewHandles: %v", err)
	}
	return h
}

func TestSandboxCoordinator(t *testing.T) {
	if _, err := NewHandles(nil, types.SandboxPolicy{}, newMetaFake()); !errors.Is(err, ErrNilSandbox) {
		t.Fatalf("nil sandbox err = %v, want ErrNilSandbox", err)
	}
	if _, err := NewHandles(&fakeSandbox{}, types.SandboxPolicy{}, nil); !errors.Is(err, ErrNilWorkspaceMeta) {
		t.Fatalf("nil meta err = %v, want ErrNilWorkspaceMeta", err)
	}

	sb := &coordSandbox{}
	meta := newMetaFake(ownerA(1))
	h := newCoord(t, sb, meta)
	ctx := context.Background()

	w, err := h.Acquire(ctx, "s1", ownerA(1))
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if again, err := h.Acquire(ctx, "s1", ownerA(1)); err != nil || again != w {
		t.Fatalf("second acquire = %v, %v, want the same handle", again, err)
	}
	sb.mu.Lock()
	if sb.opens != 1 {
		t.Fatalf("opens = %d, want 1", sb.opens)
	}
	sb.mu.Unlock()

	snap, err := h.Publish(ctx, "s1", ownerA(1))
	if err != nil || snap.Ref != "snap-a" || snap.Generation != 1 {
		t.Fatalf("publish = %+v err = %v, want snap-a at generation 1", snap, err)
	}
	sb.mu.Lock()
	ws := sb.ws[0]
	sb.mu.Unlock()
	if ws.closes != 0 {
		t.Fatalf("publish closed the handle %d times", ws.closes)
	}
	if len(meta.recorded) != 1 || meta.recorded[0].ResourceRef != "res-a" {
		t.Fatalf("cleanup records = %+v", meta.recorded)
	}

	if err := h.Release(ctx, "s1", ownerA(1)); err != nil {
		t.Fatalf("release: %v", err)
	}
	if ws.closes != 1 {
		t.Fatalf("closes = %d, want 1", ws.closes)
	}
	if len(meta.cleanups) != 0 {
		t.Fatalf("release kept the cleanup record: %v", meta.cleanups)
	}

	if err := h.Sweep(ctx, 0); !errors.Is(err, ErrZeroLimit) {
		t.Fatalf("zero-limit sweep err = %v, want ErrZeroLimit", err)
	}
}

// publishTwiceWorkspace mints a fresh snapshot ref on every Snapshot call,
// the way a mutating live workspace does. A fixed ref cannot reproduce the
// stale-version refusal a second publication hits in the real stores.
type publishTwiceWorkspace struct {
	fakeWorkspace
	snaps int
}

func (w *publishTwiceWorkspace) Snapshot(context.Context) (types.WorkspaceRef, error) {
	w.snaps++
	return types.WorkspaceRef(fmt.Sprintf("snap-%d", w.snaps)), nil
}

// publishTwiceSandbox opens one publishTwiceWorkspace for the coordinator.
type publishTwiceSandbox struct{}

func (s *publishTwiceSandbox) Open(context.Context, types.WorkspaceRef, types.SandboxPolicy) (types.Workspace, error) {
	return &publishTwiceWorkspace{}, nil
}

func TestSandboxCoordinatorPublishTwice(t *testing.T) {
	t.Run("publish twice advances the generation", func(t *testing.T) {
		runs := stores.NewMemoryRuns()
		sessions := stores.NewMemorySessionLog(
			stores.WithSessionPrincipals(types.PrincipalFrom),
			stores.WithSessionWorkspaceOwnerGuard(runs),
		)
		pctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "acme", Subject: "alice"})
		if _, err := sessions.Append(pctx, "s1", 0, types.Message{
			Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "start"}},
		}); err != nil {
			t.Fatal(err)
		}
		lease, err := runs.Start(pctx, stores.Run{SessionID: "s1", RunID: "run-1", Flow: "flights", Backend: "scripted"}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		owner := types.WorkspaceOwner{RunID: "run-1", LeaseGeneration: lease.Generation}
		ctx := types.WithRunInfo(pctx, types.RunInfo{SessionID: "s1", RunID: "run-1"})

		h, err := NewHandles(&publishTwiceSandbox{}, types.SandboxPolicy{Lifecycle: types.PerCall}, sessions)
		if err != nil {
			t.Fatalf("NewHandles: %v", err)
		}
		if _, err := h.Acquire(ctx, "s1", owner); err != nil {
			t.Fatalf("acquire: %v", err)
		}

		first, err := h.Publish(ctx, "s1", owner)
		if err != nil || first.Ref != "snap-1" || first.Generation != 1 {
			t.Fatalf("first publish = %+v err = %v, want snap-1 at generation 1", first, err)
		}
		second, err := h.Publish(ctx, "s1", owner)
		if err != nil {
			t.Fatalf("second publish: %v", err)
		}
		if second.Ref != "snap-2" || second.Generation != 2 {
			t.Fatalf("second publish = %+v, want snap-2 at generation 2", second)
		}
		m, ok, err := sessions.WorkspaceMeta(ctx, "s1")
		if err != nil || !ok {
			t.Fatalf("workspace meta ok = %v err = %v, want a stored row", ok, err)
		}
		if m.Ref != second.Ref || m.Generation != 2 {
			t.Fatalf("durable meta = %+v, want %q at generation 2", m, second.Ref)
		}
	})
}

func TestCoordinatorSharedInstance(t *testing.T) {
	sb := &coordSandbox{}
	meta := newMetaFake(ownerA(1))
	h := newCoord(t, sb, meta)

	ts, err := New(&coordSandbox{}, types.SandboxPolicy{Lifecycle: types.PerCall}, WithCoordinator(h))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s, ok := ts.(set)
	if !ok {
		t.Fatalf("tool set type = %T", ts)
	}
	if s.Coordinator() != types.SandboxHandles(h) {
		t.Fatalf("tool set coordinator = %v, want the registered instance", s.Coordinator())
	}
}

func TestSandboxHandleOwner(t *testing.T) {
	t.Run("sandbox.handle-owner-exclusive", func(t *testing.T) {
		sb := &coordSandbox{}
		meta := newMetaFake(ownerA(1))
		h := newCoord(t, sb, meta)
		ctx := context.Background()

		if _, err := h.Acquire(ctx, "s1", ownerA(1)); err != nil {
			t.Fatalf("holder acquire: %v", err)
		}
		sb.mu.Lock()
		opens := sb.opens
		sb.mu.Unlock()

		if _, err := h.Acquire(ctx, "s1", ownerA(2)); !errors.Is(err, types.ErrRunNotActive) {
			t.Fatalf("non-holder acquire err = %v, want ErrRunNotActive", err)
		}
		sb.mu.Lock()
		defer sb.mu.Unlock()
		if sb.opens != opens {
			t.Fatalf("refused acquire opened a workspace: opens = %d, want %d", sb.opens, opens)
		}
	})
}

func TestSandboxHandleFenced(t *testing.T) {
	t.Run("sandbox.handle-owner-fenced", func(t *testing.T) {
		sb := &coordSandbox{}
		meta := newMetaFake(ownerA(1))
		h := newCoord(t, sb, meta)
		ctx := context.Background()

		if _, err := h.Acquire(ctx, "s1", ownerA(1)); err != nil {
			t.Fatalf("acquire: %v", err)
		}
		if _, err := h.Publish(ctx, "s1", ownerA(1)); err != nil {
			t.Fatalf("publish: %v", err)
		}
		stale := ownerA(2)
		if _, err := h.Publish(ctx, "s1", stale); !errors.Is(err, types.ErrRunNotActive) {
			t.Fatalf("stale publish err = %v, want ErrRunNotActive", err)
		}
		if err := h.Release(ctx, "s1", stale); !errors.Is(err, types.ErrRunNotActive) {
			t.Fatalf("stale release err = %v, want ErrRunNotActive", err)
		}
		m, ok, err := meta.WorkspaceMeta(ctx, "s1")
		if err != nil || !ok || m.Ref != "snap-a" || m.Generation != 1 {
			t.Fatalf("durable snapshot = %+v ok = %v err = %v, want snap-a at generation 1", m, ok, err)
		}
	})
}

func TestSandboxReleaseCloseFailure(t *testing.T) {
	sb := &coordSandbox{}
	meta := newMetaFake(ownerA(1))
	h := newCoord(t, sb, meta)
	ctx := context.Background()

	w, err := h.Acquire(ctx, "s1", ownerA(1))
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	sb.mu.Lock()
	ws := sb.ws[0]
	sb.mu.Unlock()
	ws.closeErr = errors.New("close failed")

	if err := h.Release(ctx, "s1", ownerA(1)); err == nil {
		t.Fatal("release succeeded, want the close error")
	}
	meta.mu.Lock()
	aborts := meta.aborts
	records := len(meta.cleanups)
	meta.mu.Unlock()
	if aborts != 0 {
		t.Fatalf("AbortWorkspaceCleanup calls = %d, want 0 on a failed close", aborts)
	}
	if records != 1 {
		t.Fatalf("cleanup records = %d, want 1 retained after a failed close", records)
	}
	again, err := h.Acquire(ctx, "s1", ownerA(1))
	if err != nil {
		t.Fatalf("acquire after failed release: %v", err)
	}
	if again != w {
		t.Fatal("failed release dropped the live handle")
	}
	sb.mu.Lock()
	opens := sb.opens
	sb.mu.Unlock()
	if opens != 1 {
		t.Fatalf("opens = %d, want 1: the live handle stayed tracked", opens)
	}
}

func TestSandboxReleaseDetachedFromCanceledContext(t *testing.T) {
	sb := &coordSandbox{}
	meta := newMetaFake(ownerA(1))
	h := newCoord(t, sb, meta)
	ctx, cancel := context.WithCancel(context.Background())

	if _, err := h.Acquire(ctx, "s1", ownerA(1)); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	cancel()
	if err := h.Release(ctx, "s1", ownerA(1)); err != nil {
		t.Fatalf("release: %v", err)
	}
	sb.mu.Lock()
	ws := sb.ws[0]
	sb.mu.Unlock()
	if ws.closes != 1 {
		t.Fatalf("closes = %d, want 1", ws.closes)
	}
	if ws.closeCtxErr != nil {
		t.Fatalf("Close context error = %v, want a live detached context", ws.closeCtxErr)
	}
	if !ws.closeHasDeadline {
		t.Fatal("Close context has no deadline, want the close timeout")
	}
	meta.mu.Lock()
	completeCtxErr := meta.completeCtxErr
	completeDeadline := meta.completeHasDeadline
	records := len(meta.cleanups)
	meta.mu.Unlock()
	if completeCtxErr != nil {
		t.Fatalf("Complete context error = %v, want a live detached context", completeCtxErr)
	}
	if !completeDeadline {
		t.Fatal("Complete context has no deadline, want the close timeout")
	}
	if records != 0 {
		t.Fatalf("cleanup records = %d, want 0 after a detached release completion", records)
	}
}

type barrierSandbox struct {
	started chan struct{}
	release chan struct{}
	mu      sync.Mutex
	opens   int
}

func (s *barrierSandbox) Open(_ context.Context, _ types.WorkspaceRef, _ types.SandboxPolicy) (types.Workspace, error) {
	s.mu.Lock()
	s.opens++
	n := s.opens
	s.mu.Unlock()
	s.started <- struct{}{}
	<-s.release
	return &coordWorkspace{
		resource:    types.WorkspaceRef(fmt.Sprintf("res-%d", n)),
		snapshotRef: types.WorkspaceRef(fmt.Sprintf("snap-%d", n)),
	}, nil
}

func TestSandboxAcquireConcurrentOwners(t *testing.T) {
	sb := &barrierSandbox{started: make(chan struct{}, 2), release: make(chan struct{})}
	owners := []types.WorkspaceOwner{
		ownerA(1),
		{RunID: "run-2", LeaseGeneration: 1},
	}
	meta := newMetaFake(owners...)
	h, err := NewHandles(sb, types.SandboxPolicy{Lifecycle: types.PerSession}, meta, WithCleanupStore(meta))
	if err != nil {
		t.Fatalf("NewHandles: %v", err)
	}
	ctx := context.Background()
	type result struct {
		w   types.Workspace
		err error
	}
	results := make(chan result, len(owners))
	var wg sync.WaitGroup
	for _, owner := range owners {
		wg.Add(1)
		go func(owner types.WorkspaceOwner) {
			defer wg.Done()
			w, err := h.Acquire(ctx, "s1", owner)
			results <- result{w: w, err: err}
		}(owner)
	}
	for i := range owners {
		select {
		case <-sb.started:
		case <-time.After(2 * time.Second):
			close(sb.release)
			wg.Wait()
			t.Fatalf("Acquire held the global lock across Open: %d of %d owners opened concurrently", i, len(owners))
		}
	}
	close(sb.release)
	wg.Wait()
	close(results)
	seen := make(map[types.Workspace]bool)
	for res := range results {
		if res.err != nil {
			t.Fatalf("acquire: %v", res.err)
		}
		if seen[res.w] {
			t.Fatal("two owners received the same live handle")
		}
		seen[res.w] = true
	}
}

func TestSandboxSweepStaleResourceClosesByRef(t *testing.T) {
	sb := &coordSandbox{}
	meta := newMetaFake(ownerA(1))
	h := newCoord(t, sb, meta)
	ctx := context.Background()

	w, err := h.Acquire(ctx, "s1", ownerA(1))
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	stale := stores.WorkspaceCleanupRecord{SessionID: "s1", Owner: ownerA(1), ResourceRef: "res-old"}
	meta.mu.Lock()
	meta.cleanups = []stores.WorkspaceCleanupRecord{stale}
	meta.mu.Unlock()

	if err := h.Sweep(ctx, 10); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	sb.mu.Lock()
	ws := sb.ws[0]
	opens := sb.opens
	closed := sb.closed["res-old"]
	sb.mu.Unlock()
	if ws.closes != 0 {
		t.Fatalf("local handle closes = %d, want 0 for a stale cleanup record", ws.closes)
	}
	if closed != 1 {
		t.Fatalf("CloseByRef(res-old) calls = %d, want 1", closed)
	}
	again, err := h.Acquire(ctx, "s1", ownerA(1))
	if err != nil || again != w {
		t.Fatalf("acquire after stale sweep = %v, %v, want the live handle", again, err)
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if sb.opens != opens {
		t.Fatalf("sweep opened a workspace: opens = %d, want %d", sb.opens, opens)
	}
}

func TestSandboxSweepCanceledAfterClaim(t *testing.T) {
	t.Run("completion uses a detached bounded context", func(t *testing.T) {
		sb := &coordSandbox{}
		meta := newMetaFake(ownerA(1))
		h := newCoord(t, sb, meta)
		ctx, cancel := context.WithCancel(context.Background())
		if _, err := h.Acquire(ctx, "s1", ownerA(1)); err != nil {
			t.Fatalf("acquire: %v", err)
		}
		meta.onClaim = cancel
		if err := h.Sweep(ctx, 10); err != nil {
			t.Fatalf("sweep: %v", err)
		}
		meta.mu.Lock()
		completeCtxErr := meta.completeCtxErr
		deadline := meta.completeHasDeadline
		records := len(meta.cleanups)
		claims := len(meta.claims)
		aborts := meta.aborts
		meta.mu.Unlock()
		if aborts != 0 {
			t.Fatalf("aborts = %d, want 0 on a successful close", aborts)
		}
		if completeCtxErr != nil {
			t.Fatalf("Complete context error = %v, want a live detached context", completeCtxErr)
		}
		if !deadline {
			t.Fatal("Complete context has no deadline, want the close timeout")
		}
		if records != 0 || claims != 0 {
			t.Fatalf("records = %d claims = %d, want both cleared", records, claims)
		}
	})

	t.Run("close failure aborts with a detached bounded context", func(t *testing.T) {
		sb := &coordSandbox{}
		meta := newMetaFake(ownerA(1))
		h := newCoord(t, sb, meta)
		ctx, cancel := context.WithCancel(context.Background())
		if _, err := h.Acquire(ctx, "s1", ownerA(1)); err != nil {
			t.Fatalf("acquire: %v", err)
		}
		sb.mu.Lock()
		ws := sb.ws[0]
		sb.mu.Unlock()
		ws.closeErr = errors.New("close failed")
		meta.onClaim = cancel
		if err := h.Sweep(ctx, 10); err != nil {
			t.Fatalf("sweep: %v", err)
		}
		meta.mu.Lock()
		aborts := meta.aborts
		abortCtxErr := meta.abortCtxErr
		abortDeadline := meta.abortHasDeadline
		records := len(meta.cleanups)
		claims := len(meta.claims)
		meta.mu.Unlock()
		if aborts != 1 {
			t.Fatalf("aborts = %d, want 1 after a failed close", aborts)
		}
		if abortCtxErr != nil {
			t.Fatalf("Abort context error = %v, want a live detached context", abortCtxErr)
		}
		if !abortDeadline {
			t.Fatal("Abort context has no deadline, want the close timeout")
		}
		if records != 1 || claims != 0 {
			t.Fatalf("records = %d claims = %d, want the record retained and the claim released", records, claims)
		}

		ws.closeErr = nil
		meta.mu.Lock()
		meta.onClaim = nil
		meta.mu.Unlock()
		if err := h.Sweep(context.Background(), 10); err != nil {
			t.Fatalf("retry sweep: %v", err)
		}
		meta.mu.Lock()
		defer meta.mu.Unlock()
		if len(meta.cleanups) != 0 {
			t.Fatalf("records after retry = %d, want 0", len(meta.cleanups))
		}
	})
}

func TestSandboxSweepCompleteFailureReleasesClaim(t *testing.T) {
	sb := &coordSandbox{}
	meta := newMetaFake(ownerA(1))
	h := newCoord(t, sb, meta)
	ctx := context.Background()
	if _, err := h.Acquire(ctx, "s1", ownerA(1)); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	meta.mu.Lock()
	meta.completeErr = errors.New("complete failed")
	meta.mu.Unlock()
	if err := h.Sweep(ctx, 10); err != nil {
		t.Fatalf("sweep: %v", err)
	}
	meta.mu.Lock()
	aborts := meta.aborts
	records := len(meta.cleanups)
	claims := len(meta.claims)
	meta.completeErr = nil
	meta.mu.Unlock()
	if aborts != 1 {
		t.Fatalf("aborts = %d, want 1 after a failed completion", aborts)
	}
	if records != 1 {
		t.Fatalf("records = %d, want 1 retained after a failed completion", records)
	}
	if claims != 0 {
		t.Fatalf("claims = %d, want 0 after a failed completion", claims)
	}
	if err := h.Sweep(ctx, 10); err != nil {
		t.Fatalf("retry sweep: %v", err)
	}
	meta.mu.Lock()
	defer meta.mu.Unlock()
	if len(meta.cleanups) != 0 {
		t.Fatalf("records after retry = %d, want 0", len(meta.cleanups))
	}
	sb.mu.Lock()
	closed := sb.closed["res-a"]
	sb.mu.Unlock()
	if closed != 1 {
		t.Fatalf("CloseByRef(res-a) calls = %d, want 1 on the retry", closed)
	}
}

func TestSandboxReleaseClosesAcquired(t *testing.T) {
	t.Run("sandbox.release-closes-acquired-handle", func(t *testing.T) {
		sb := &coordSandbox{}
		meta := newMetaFake(ownerA(1))
		h := newCoord(t, sb, meta)
		ctx := context.Background()

		if _, err := h.Acquire(ctx, "s1", ownerA(1)); err != nil {
			t.Fatalf("acquire: %v", err)
		}
		if err := h.Release(ctx, "s1", ownerA(1)); err != nil {
			t.Fatalf("release: %v", err)
		}
		sb.mu.Lock()
		ws := sb.ws[0]
		opens := sb.opens
		sb.mu.Unlock()
		if ws.closes != 1 {
			t.Fatalf("closes = %d, want exactly 1", ws.closes)
		}
		if err := h.Release(ctx, "s1", ownerA(1)); !errors.Is(err, types.ErrRunNotActive) {
			t.Fatalf("double release err = %v, want ErrRunNotActive", err)
		}
		sb.mu.Lock()
		defer sb.mu.Unlock()
		if sb.opens != opens {
			t.Fatalf("release opened a fresh workspace: opens = %d, want %d", sb.opens, opens)
		}
	})
}
