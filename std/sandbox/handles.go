package sandbox

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// ErrNilWorkspaceMeta is returned by NewHandles when no durable workspace
// metadata surface is supplied.
var ErrNilWorkspaceMeta = errors.New("gohan: sandbox coordinator requires a durable workspace metadata surface")

// ErrZeroLimit is returned by Sweep when the limit is not positive.
var ErrZeroLimit = errors.New("gohan: sandbox sweep limit must be positive")

// HandlesOption adjusts the coordinator at construction.
type HandlesOption func(*Handles)

// WithCleanupStore wires the durable cleanup-record surface. Without it,
// Acquire skips the owner and claim checks and Sweep has nothing to sweep.
func WithCleanupStore(sc stores.SessionWorkspaceCleanup) HandlesOption {
	return func(h *Handles) { h.cleanup = sc }
}

// Handles is the sandbox lifecycle coordinator. It owns one live workspace
// per (session, owner), publishes generation-fenced snapshots through the
// durable metadata surface, and sweeps leftover resources from the durable
// cleanup records.
type Handles struct {
	sb      types.Sandbox
	p       types.SandboxPolicy
	meta    stores.SessionWorkspaceMeta
	cleanup stores.SessionWorkspaceCleanup

	mu   sync.Mutex
	live map[string]map[types.WorkspaceOwner]*liveHandle
}

// liveHandle is one acquired workspace and the cleanup record its
// acquisition persisted. The record's ResourceRef identifies the exact
// live resource Open returned.
type liveHandle struct {
	mu     sync.Mutex
	w      types.Workspace
	record stores.WorkspaceCleanupRecord
	gone   bool
}

// NewHandles builds the coordinator from the adapter, the policy and the
// durable metadata surface. The caller passes the same instance to the
// tool set and to the build registration.
func NewHandles(sb types.Sandbox, p types.SandboxPolicy, meta stores.SessionWorkspaceMeta, opts ...HandlesOption) (*Handles, error) {
	if sb == nil {
		return nil, ErrNilSandbox
	}
	if meta == nil {
		return nil, ErrNilWorkspaceMeta
	}
	h := &Handles{
		sb:   sb,
		p:    p,
		meta: meta,
		live: make(map[string]map[types.WorkspaceOwner]*liveHandle),
	}
	for _, opt := range opts {
		opt(h)
	}
	return h, nil
}

// Acquire returns the owner's live handle, or opens one from the stored
// snapshot when the owner holds none. A stale owner or a session a cleanup
// claim excludes is refused before any provider call. Per-handle locking
// serializes one (session, owner) without blocking other owners, and a
// handle marked gone makes a waiting acquirer retry the lookup.
func (h *Handles) Acquire(ctx context.Context, sessionID string, owner types.WorkspaceOwner) (types.Workspace, error) {
	for {
		l := h.entry(sessionID, owner)
		if l == nil {
			cand := &liveHandle{}
			cand.mu.Lock()
			h.mu.Lock()
			m := h.live[sessionID]
			if m == nil {
				m = make(map[types.WorkspaceOwner]*liveHandle)
				h.live[sessionID] = m
			}
			existing := m[owner]
			if existing == nil {
				m[owner] = cand
			}
			h.mu.Unlock()
			if existing != nil {
				cand.mu.Unlock()
				l = existing
				l.mu.Lock()
			} else {
				l = cand
			}
		} else {
			l.mu.Lock()
		}
		if l.gone {
			l.mu.Unlock()
			continue
		}
		if l.w != nil {
			w := l.w
			l.mu.Unlock()
			return w, nil
		}
		if err := h.openAndTrack(ctx, sessionID, owner, l); err != nil {
			l.gone = true
			h.drop(sessionID, owner, l)
			l.mu.Unlock()
			return nil, err
		}
		w := l.w
		l.mu.Unlock()
		return w, nil
	}
}

// openAndTrack validates and opens the workspace for a placeholder handle
// whose mutex is held, then records the cleanup row before publishing it.
func (h *Handles) openAndTrack(ctx context.Context, sessionID string, owner types.WorkspaceOwner, l *liveHandle) error {
	if h.cleanup != nil {
		if err := h.cleanup.ValidateWorkspaceAcquire(ctx, sessionID, owner); err != nil {
			return fmt.Errorf("acquire workspace session %s: %w", sessionID, err)
		}
	}
	ref := types.WorkspaceRef("")
	if meta, ok, err := h.meta.WorkspaceMeta(ctx, sessionID); err != nil {
		return err
	} else if ok {
		ref = meta.Ref
	}
	w, err := h.sb.Open(ctx, ref, h.p)
	if err != nil {
		return fmt.Errorf("open workspace: %w", err)
	}
	rec := stores.WorkspaceCleanupRecord{SessionID: sessionID, Owner: owner}
	if rr, ok := w.(types.WorkspaceResource); ok {
		rec.ResourceRef = rr.ResourceRef()
	}
	if h.cleanup != nil {
		if err := h.cleanup.RecordWorkspaceCleanup(ctx, sessionID, owner, rec.ResourceRef); err != nil {
			if closeErr := closeWorkspace(ctx, w); closeErr != nil {
				slog.Warn("sandbox workspace close failed", "error", closeErr)
			}
			return fmt.Errorf("record workspace cleanup session %s: %w", sessionID, err)
		}
	}
	l.w = w
	l.record = rec
	return nil
}

// Publish snapshots the owner's live handle and writes the durable
// metadata under the generation compare-and-set. The handle and the
// cleanup record stay: a publication is not a release.
func (h *Handles) Publish(ctx context.Context, sessionID string, owner types.WorkspaceOwner) (types.WorkspaceSnapshot, error) {
	l := h.entry(sessionID, owner)
	if l == nil {
		return types.WorkspaceSnapshot{}, fmt.Errorf("publish workspace session %s: %w", sessionID, types.ErrRunNotActive)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gone || l.w == nil {
		return types.WorkspaceSnapshot{}, fmt.Errorf("publish workspace session %s: %w", sessionID, types.ErrRunNotActive)
	}
	ref, err := l.w.Snapshot(ctx)
	if err != nil {
		return types.WorkspaceSnapshot{}, fmt.Errorf("snapshot workspace: %w", err)
	}
	meta, ok, err := h.meta.WorkspaceMeta(ctx, sessionID)
	if err != nil {
		return types.WorkspaceSnapshot{}, err
	}
	expected := int64(0)
	if ok {
		expected = meta.Generation
	}
	generation, err := h.meta.SetWorkspaceMeta(ctx, sessionID, expected, stores.WorkspaceMeta{Ref: ref, Generation: expected + 1, Owner: owner})
	if err != nil {
		return types.WorkspaceSnapshot{}, err
	}
	return types.WorkspaceSnapshot{Ref: ref, Generation: generation}, nil
}

// Release closes the exact workspace Acquire returned and removes only its
// cleanup record after a successful close. A failed close retains both the
// live handle and the cleanup record for the next sweep. A stale owner
// holds no handle here and is refused.
func (h *Handles) Release(ctx context.Context, sessionID string, owner types.WorkspaceOwner) error {
	l := h.entry(sessionID, owner)
	if l == nil {
		return fmt.Errorf("release workspace session %s: %w", sessionID, types.ErrRunNotActive)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gone || l.w == nil {
		return fmt.Errorf("release workspace session %s: %w", sessionID, types.ErrRunNotActive)
	}
	if err := closeWorkspace(ctx, l.w); err != nil {
		return err
	}
	l.gone = true
	h.drop(sessionID, owner, l)
	if h.cleanup != nil {
		if err := h.cleanup.CompleteWorkspaceCleanup(ctx, l.record); err != nil {
			slog.Warn("sandbox cleanup record removal failed", "error", err)
		}
	}
	return nil
}

// Sweep processes at most limit durable cleanup records: it claims each
// exactly, closes the exact local handle whose cleanup record matches the
// claim and closes by resource identity otherwise, and never opens a
// workspace. A live session lease refuses the claim and the record waits
// for the next sweep. A failed close keeps the record and releases the
// claim; a failed completion also releases the claim so the next sweep
// retries. Claim follow-up work runs under a fresh detached bounded context.
func (h *Handles) Sweep(ctx context.Context, limit int) error {
	if limit <= 0 {
		return fmt.Errorf("sweep workspace: %w", ErrZeroLimit)
	}
	if h.cleanup == nil {
		return nil
	}
	recs, err := h.cleanup.CleanupCandidates(ctx, limit)
	if err != nil {
		return err
	}
	for _, rec := range recs {
		claimed, err := h.cleanup.ClaimWorkspaceCleanup(ctx, rec)
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		if err := h.sweepOne(ctx, rec); err != nil {
			slog.Warn("sandbox sweep close failed", "session", rec.SessionID, "error", err)
			h.abortCleanup(ctx, rec)
			continue
		}
		if err := h.completeCleanup(ctx, rec); err != nil {
			slog.Warn("sandbox cleanup record removal failed", "error", err)
			h.abortCleanup(ctx, rec)
		}
	}
	return nil
}

// completeCleanup removes the claimed record under a fresh detached
// bounded context so a canceled sweep still settles the claim.
func (h *Handles) completeCleanup(ctx context.Context, rec stores.WorkspaceCleanupRecord) error {
	opCtx, cancel := detachedCloseContext(ctx)
	defer cancel()
	return h.cleanup.CompleteWorkspaceCleanup(opCtx, rec)
}

// abortCleanup releases the claim under a fresh detached bounded context so
// a canceled sweep still leaves the exact record retryable.
func (h *Handles) abortCleanup(ctx context.Context, rec stores.WorkspaceCleanupRecord) {
	opCtx, cancel := detachedCloseContext(ctx)
	defer cancel()
	if err := h.cleanup.AbortWorkspaceCleanup(opCtx, rec); err != nil {
		slog.Warn("sandbox cleanup claim release failed", "error", err)
	}
}

// sweepOne closes the claimed record's exact resource: the local handle
// when this pod holds it for that same cleanup record, otherwise a close by
// resource identity. It never opens a workspace and detaches the close from
// a canceled sweep context.
func (h *Handles) sweepOne(ctx context.Context, rec stores.WorkspaceCleanupRecord) error {
	l := h.entry(rec.SessionID, rec.Owner)
	if l != nil {
		l.mu.Lock()
		if !l.gone && l.w != nil && l.record == rec {
			err := closeWorkspace(ctx, l.w)
			if err != nil {
				l.mu.Unlock()
				return err
			}
			l.gone = true
			h.drop(rec.SessionID, rec.Owner, l)
			l.mu.Unlock()
			return nil
		}
		l.mu.Unlock()
	}
	if rec.ResourceRef == "" {
		return fmt.Errorf("sweep session %s: no resource identity recorded", rec.SessionID)
	}
	res, ok := h.sb.(types.SandboxResources)
	if !ok {
		return fmt.Errorf("sweep session %s: sandbox cannot close by resource identity", rec.SessionID)
	}
	closeCtx, cancel := detachedCloseContext(ctx)
	defer cancel()
	return res.CloseByRef(closeCtx, rec.ResourceRef)
}

// entry reports the owner's live handle under the map mutex only.
func (h *Handles) entry(sessionID string, owner types.WorkspaceOwner) *liveHandle {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.live[sessionID]
	if m == nil {
		return nil
	}
	return m[owner]
}

// drop removes l from the map when it is still the registered handle, so a
// concurrent replacement is never dropped by a stale closer.
func (h *Handles) drop(sessionID string, owner types.WorkspaceOwner, l *liveHandle) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.live[sessionID]
	if m == nil || m[owner] != l {
		return
	}
	delete(m, owner)
	if len(m) == 0 {
		delete(h.live, sessionID)
	}
}
