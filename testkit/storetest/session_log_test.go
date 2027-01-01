package storetest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// fakeSessionLog is a deliberately simple implementation of the port used
// to exercise the suite itself.
type fakeSessionLog struct {
	mu       sync.Mutex
	sessions map[string]*fakeHistory
	clock    time.Time
	msgSeq   int
}

type fakeHistory struct {
	msgs         []types.Message
	version      int64
	lastActivity time.Time
	title        string
	titleLocked  bool
	archived     bool
	pinned       bool
	hold         string
	control      stores.SessionControl
	kind         stores.SessionKind
	linked       bool
	parentID     string
	kidsOf       map[stores.SessionKind][]string
}

func newFakeSessionLog(context.Context) (SessionLogStore, error) {
	return &fakeSessionLog{
		sessions: map[string]*fakeHistory{},
		clock:    time.Now(),
	}, nil
}

func (f *fakeSessionLog) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.clock
}

func (f *fakeSessionLog) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clock = f.clock.Add(d)
}

func (f *fakeSessionLog) principal(ctx context.Context) (types.Principal, error) {
	p, ok := types.PrincipalFrom(ctx)
	if !ok {
		return types.Principal{}, types.ErrNoPrincipal
	}
	if p.Tenant != suiteTenant {
		return types.Principal{}, types.ErrSessionForbidden
	}
	return p, nil
}

func (f *fakeSessionLog) Load(_ context.Context, id string) (SessionHistory, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.sessions[id]
	if !ok {
		return SessionHistory{}, fmt.Errorf("session %s: not found", id)
	}
	return SessionHistory{Messages: append([]types.Message(nil), h.msgs...), Version: h.version}, nil
}

func (f *fakeSessionLog) Append(_ context.Context, id string, expected int64, msgs ...types.Message) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.sessions[id]
	if !ok {
		if expected != 0 {
			return 0, types.ErrVersionConflict
		}
		h = &fakeHistory{lastActivity: f.clock}
		f.sessions[id] = h
	}
	if expected != h.version {
		return 0, types.ErrVersionConflict
	}
	stored := make([]types.Message, len(msgs))
	copy(stored, msgs)
	for i := range stored {
		f.msgSeq++
		stored[i].ID = fmt.Sprintf("m%d", f.msgSeq)
	}
	h.lastActivity = f.clock
	h.msgs = append(h.msgs, stored...)
	h.version += int64(len(stored))
	return h.version, nil
}

func (f *fakeSessionLog) removeLocked(id string) bool {
	h, ok := f.sessions[id]
	if !ok {
		return false
	}
	for _, kind := range []stores.SessionKind{stores.SessionChild, stores.SessionShadow} {
		kids := slices.Clone(h.kidsOf[kind])
		for _, kid := range kids {
			f.removeLocked(kid)
		}
	}
	if parent := f.sessions[h.parentID]; parent != nil {
		for kind, ids := range parent.kidsOf {
			if i := slices.Index(ids, id); i >= 0 {
				parent.kidsOf[kind] = slices.Delete(ids, i, i+1)
			}
		}
	}
	delete(f.sessions, id)
	return true
}

func (f *fakeSessionLog) Purge(_ context.Context, olderThan time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := make([]string, 0, len(f.sessions))
	for id := range f.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	n := 0
	for _, id := range ids {
		h, ok := f.sessions[id]
		if !ok || h.pinned || h.hold != "" {
			continue
		}
		if h.lastActivity.Before(olderThan) && f.removeLocked(id) {
			n++
		}
	}
	return n, nil
}

func (f *fakeSessionLog) Delete(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.removeLocked(id) {
		return errors.New("not found")
	}
	return nil
}

func (f *fakeSessionLog) linkCycleLocked(parentID, childID string) bool {
	seen := map[string]bool{}
	for cur := parentID; cur != "" && !seen[cur]; {
		if cur == childID {
			return true
		}
		seen[cur] = true
		h := f.sessions[cur]
		if h == nil {
			return false
		}
		cur = h.parentID
	}
	return false
}

func (f *fakeSessionLog) Link(ctx context.Context, parentID, childID string, kind stores.SessionKind) error {
	if _, err := f.principal(ctx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	parent, ok := f.sessions[parentID]
	if !ok {
		return fmt.Errorf("session %s: %w", parentID, stores.ErrSessionNotFound)
	}
	child, ok := f.sessions[childID]
	if !ok {
		return fmt.Errorf("session %s: %w", childID, stores.ErrSessionNotFound)
	}
	if child.linked {
		return fmt.Errorf("session %s: %w", childID, stores.ErrSessionLinked)
	}
	if kind != stores.SessionChild && kind != stores.SessionShadow {
		return fmt.Errorf("session %s: kind %d cannot be linked", childID, int(kind))
	}
	if f.linkCycleLocked(parentID, childID) {
		return fmt.Errorf("session %s: link cycle", childID)
	}
	child.kind = kind
	child.linked = true
	child.parentID = parentID
	if parent.kidsOf == nil {
		parent.kidsOf = map[stores.SessionKind][]string{}
	}
	parent.kidsOf[kind] = append(parent.kidsOf[kind], childID)
	return nil
}

func (f *fakeSessionLog) UpdateSession(ctx context.Context, sessionID string, p stores.SessionPatch) error {
	if _, err := f.principal(ctx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session %s: %w", sessionID, stores.ErrSessionNotFound)
	}
	if p.Title != nil {
		h.title = *p.Title
		h.titleLocked = true
	}
	if p.Archived != nil {
		h.archived = *p.Archived
	}
	if p.Pinned != nil {
		h.pinned = *p.Pinned
	}
	if p.Hold != nil {
		h.hold = *p.Hold
	}
	return nil
}

func (f *fakeSessionLog) SetGeneratedTitle(ctx context.Context, sessionID, title string) (bool, error) {
	if _, err := f.principal(ctx); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.sessions[sessionID]
	if !ok {
		return false, fmt.Errorf("session %s: %w", sessionID, stores.ErrSessionNotFound)
	}
	if h.title != "" || h.titleLocked {
		return false, nil
	}
	h.title = title
	h.titleLocked = true
	return true, nil
}

func (f *fakeSessionLog) Control(ctx context.Context, sessionID string) (stores.SessionControl, error) {
	if _, err := f.principal(ctx); err != nil {
		return stores.ControlAgent, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.sessions[sessionID]
	if !ok {
		return stores.ControlAgent, nil
	}
	return h.control, nil
}

func (f *fakeSessionLog) SetControl(ctx context.Context, sessionID string, control stores.SessionControl) error {
	if _, err := f.principal(ctx); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	h, ok := f.sessions[sessionID]
	if !ok {
		return fmt.Errorf("session %s: %w", sessionID, stores.ErrSessionNotFound)
	}
	h.control = control
	return nil
}

func (f *fakeSessionLog) Sessions(ctx context.Context, owner types.SessionOwner, q stores.SessionQuery) ([]stores.SessionMeta, string, error) {
	p, err := f.principal(ctx)
	if err != nil {
		return nil, "", err
	}
	if p.Tenant != owner.Tenant {
		return nil, "", types.ErrSessionForbidden
	}
	subject := owner.Subject
	if p.Subject != subject && !slices.Contains(p.Scopes, types.ScopeSessionRead) {
		subject = p.Subject
	}
	kinds := q.Kinds
	if len(kinds) == 0 {
		kinds = []stores.SessionKind{stores.SessionPrimary, stores.SessionFork}
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 25
	}
	var afterID string
	var afterTS time.Time
	if q.After != "" {
		nanoStr, id, ok := strings.Cut(q.After, ":")
		afterNano, err := strconv.ParseInt(nanoStr, 10, 64)
		if !ok || err != nil || id == "" {
			return nil, "", types.ErrInputInvalid
		}
		afterID = id
		afterTS = time.Unix(0, afterNano)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	var matches []stores.SessionMeta
	for id, h := range f.sessions {
		if subject != suiteSubject {
			continue
		}
		if q.Archived != nil {
			if h.archived != *q.Archived {
				continue
			}
		} else if h.archived {
			continue
		}
		if q.Control != nil && h.control != *q.Control {
			continue
		}
		if !slices.Contains(kinds, h.kind) {
			continue
		}
		if afterID != "" && (h.lastActivity.After(afterTS) || (h.lastActivity.Equal(afterTS) && id <= afterID)) {
			continue
		}
		matches = append(matches, stores.SessionMeta{
			ID:           id,
			Owner:        owner,
			Title:        h.title,
			TitleLocked:  h.titleLocked,
			Archived:     h.archived,
			Pinned:       h.pinned,
			Kind:         h.kind,
			Messages:     len(h.msgs),
			LastActivity: h.lastActivity,
			Control:      h.control,
			Hold:         h.hold,
		})
	}
	sort.Slice(matches, func(i, j int) bool {
		a, b := matches[i], matches[j]
		if !a.LastActivity.Equal(b.LastActivity) {
			return a.LastActivity.After(b.LastActivity)
		}
		return a.ID < b.ID
	})
	hasMore := len(matches) > limit
	if hasMore {
		matches = matches[:limit]
	}
	var cursor string
	if hasMore && len(matches) > 0 {
		last := matches[len(matches)-1]
		cursor = fmt.Sprintf("%d:%s", last.LastActivity.UnixNano(), last.ID)
	}
	return matches, cursor, nil
}

func TestStoretestSessionLog(t *testing.T) {
	SessionLog(t, newFakeSessionLog)
}
