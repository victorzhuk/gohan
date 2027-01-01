// Package storetest holds conformance suites for the store ports. Each
// suite takes the implementation through an injected factory and stays
// independent of any concrete store package.
package storetest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// SessionLogStore is the port under test. It mirrors the consumer-owned
// interface the stores declare; implementations adapt to it in their own
// binding tests.
type SessionLogStore interface {
	Load(ctx context.Context, sessionID string) (SessionHistory, error)
	Append(ctx context.Context, sessionID string, expectedVersion int64, msgs ...types.Message) (int64, error)
	Purge(ctx context.Context, olderThan time.Time) (int, error)
	Delete(ctx context.Context, sessionID string) error
}

// SessionHistory carries the fields the port contract speaks about.
type SessionHistory struct {
	Messages []types.Message
	Version  int64
}

// SessionLogFactory builds a fresh, empty SessionLog per test.
type SessionLogFactory func(ctx context.Context) (SessionLogStore, error)

// SessionClock drives the session index clock. Implementations whose
// LastActivity uses a controllable clock expose it so the suite can prove
// ordering, ties and cutoff boundaries.
type SessionClock interface {
	Now() time.Time
	Advance(d time.Duration)
}

// SessionController is the optional runtime control surface.
type SessionController interface {
	Control(ctx context.Context, sessionID string) (stores.SessionControl, error)
	SetControl(ctx context.Context, sessionID string, control stores.SessionControl) error
}

// SessionLinker is the optional parent/child link surface.
type SessionLinker interface {
	Link(ctx context.Context, parentID, childID string, kind stores.SessionKind) error
}

const (
	suiteTenant  = "t1"
	suiteSubject = "u1"
)

var suitePrincipal = types.Principal{
	Tenant:  suiteTenant,
	Subject: suiteSubject,
	Scopes: []string{
		types.ScopeSessionRead,
		types.ScopeSessionWrite,
		types.ScopeSessionHold,
		types.ScopeSessionControl,
	},
}

func sessionCtx() context.Context {
	return types.WithPrincipal(context.Background(), suitePrincipal)
}

func suiteOwner() types.SessionOwner {
	return types.SessionOwner{Tenant: suiteTenant, Subject: suiteSubject}
}

func findSessionMeta(metas []stores.SessionMeta, id string) (stores.SessionMeta, bool) {
	for _, m := range metas {
		if m.ID == id {
			return m, true
		}
	}
	return stores.SessionMeta{}, false
}

// SessionLog runs the port conformance suite against one implementation.
func SessionLog(t *testing.T, factory SessionLogFactory) {
	t.Helper()
	t.Run("append_and_load_roundtrip", func(t *testing.T) {
		s := open(t, factory)
		v, err := s.Append(ctx(), "s1", 0, msg(types.RoleUser), msg(types.RoleAssistant))
		if err != nil {
			t.Fatalf("append: %v", err)
		}
		if v != 2 {
			t.Fatalf("version after appending 2 messages = %d, want 2", v)
		}
		h, err := s.Load(ctx(), "s1")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if h.Version != 2 {
			t.Fatalf("loaded version = %d, want 2", h.Version)
		}
		if len(h.Messages) != 2 {
			t.Fatalf("loaded %d messages, want 2", len(h.Messages))
		}
		for i, want := range []types.Role{types.RoleUser, types.RoleAssistant} {
			if h.Messages[i].Role != want {
				t.Fatalf("message %d role = %s, want %s", i, h.Messages[i].Role, want)
			}
		}
	})

	t.Run("append_assigns_stable_ids", func(t *testing.T) {
		s := open(t, factory)
		if _, err := s.Append(ctx(), "s1", 0, msg(types.RoleUser)); err != nil {
			t.Fatalf("append: %v", err)
		}
		h1, err := s.Load(ctx(), "s1")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		ids := map[string]bool{}
		for i, m := range h1.Messages {
			if m.ID == "" {
				t.Fatalf("message %d has an empty id", i)
			}
			if ids[m.ID] {
				t.Fatalf("duplicate message id %s", m.ID)
			}
			ids[m.ID] = true
		}
		h2, err := s.Load(ctx(), "s1")
		if err != nil {
			t.Fatalf("reload: %v", err)
		}
		for i, m := range h1.Messages {
			if h2.Messages[i].ID != m.ID {
				t.Fatalf("message %d id changed across loads: %s then %s", i, m.ID, h2.Messages[i].ID)
			}
		}
	})

	t.Run("append_conflict", func(t *testing.T) {
		s := open(t, factory)
		// stores.append-conflict: two writers hold the same expected
		// version; exactly one append succeeds.
		if _, err := s.Append(ctx(), "s1", 0, msg(types.RoleUser)); err != nil {
			t.Fatalf("first append: %v", err)
		}
		v2, err := s.Append(ctx(), "s1", 1, msg(types.RoleAssistant))
		if err != nil {
			t.Fatalf("append at current version: %v", err)
		}
		if _, err := s.Append(ctx(), "s1", 1, msg(types.RoleAssistant)); !errors.Is(err, types.ErrVersionConflict) {
			t.Fatalf("stale append error = %v, want ErrVersionConflict", err)
		}
		h, err := s.Load(ctx(), "s1")
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if h.Version != v2 || len(h.Messages) != int(v2) {
			t.Fatalf("loaded version = %d with %d messages, want %d", h.Version, len(h.Messages), v2)
		}
		if _, err := s.Append(ctx(), "s1", h.Version, msg(types.RoleUser)); err != nil {
			t.Fatalf("append after reload at current version: %v", err)
		}
	})

	t.Run("append_to_new_session_needs_version_zero", func(t *testing.T) {
		s := open(t, factory)
		if _, err := s.Append(ctx(), "new", 1, msg(types.RoleUser)); !errors.Is(err, types.ErrVersionConflict) {
			t.Fatalf("append to new session at version 1 = %v, want ErrVersionConflict", err)
		}
	})

	t.Run("load_missing_session_fails", func(t *testing.T) {
		s := open(t, factory)
		if _, err := s.Load(ctx(), "missing"); err == nil {
			t.Fatal("load of a missing session succeeded, want an error")
		}
	})

	t.Run("delete_removes_session", func(t *testing.T) {
		s := open(t, factory)
		if _, err := s.Append(ctx(), "s1", 0, msg(types.RoleUser)); err != nil {
			t.Fatalf("append: %v", err)
		}
		if err := s.Delete(ctx(), "s1"); err != nil {
			t.Fatalf("delete: %v", err)
		}
		if _, err := s.Load(ctx(), "s1"); err == nil {
			t.Fatal("load after delete succeeded, want an error")
		}
	})

	t.Run("purge_removes_only_sessions_older_than_cut", func(t *testing.T) {
		s := open(t, factory)
		if _, err := s.Append(ctx(), "old", 0, msg(types.RoleUser)); err != nil {
			t.Fatalf("append old: %v", err)
		}
		if _, err := s.Append(ctx(), "new", 0, msg(types.RoleUser)); err != nil {
			t.Fatalf("append new: %v", err)
		}
		n, err := s.Purge(ctx(), time.Now().Add(time.Hour))
		if err != nil {
			t.Fatalf("purge: %v", err)
		}
		if n != 2 {
			t.Fatalf("purge count = %d, want 2", n)
		}
		for _, id := range []string{"old", "new"} {
			if _, err := s.Load(ctx(), id); err == nil {
				t.Fatalf("load of purged session %s succeeded, want an error", id)
			}
		}
		n, err = s.Purge(ctx(), time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatalf("purge with past cut: %v", err)
		}
		if n != 0 {
			t.Fatalf("purge count with no candidates = %d, want 0", n)
		}
		if _, err := s.Append(ctx(), "fresh", 0, msg(types.RoleUser)); err != nil {
			t.Fatalf("append after purge: %v", err)
		}
		n, err = s.Purge(ctx(), time.Now().Add(-time.Hour))
		if err != nil {
			t.Fatalf("purge: %v", err)
		}
		if n != 0 {
			t.Fatalf("purge removed %d sessions newer than the cut, want 0", n)
		}
		if _, err := s.Load(ctx(), "fresh"); err != nil {
			t.Fatalf("load after non-purge: %v", err)
		}
	})

	t.Run("purge_interleaved_sessions", func(t *testing.T) {
		ctx := sessionCtx()
		s := open(t, factory)
		if clk, ok := s.(SessionClock); ok {
			t0 := clk.Now()
			for _, id := range []string{"old-a", "keep", "old-b"} {
				if _, err := s.Append(ctx, id, 0, msg(types.RoleUser)); err != nil {
					t.Fatalf("append %s: %v", id, err)
				}
			}
			clk.Advance(2 * time.Minute)
			if _, err := s.Append(ctx, "keep", 1, msg(types.RoleAssistant)); err != nil {
				t.Fatalf("append keep v2: %v", err)
			}
			if _, err := s.Append(ctx, "old-a", 1, msg(types.RoleAssistant)); err != nil {
				t.Fatalf("append old-a v2: %v", err)
			}
			cut := t0.Add(time.Minute)
			n, err := s.Purge(ctx, cut)
			if err != nil {
				t.Fatalf("purge: %v", err)
			}
			if n != 1 {
				t.Fatalf("interleaved purge removed %d sessions, want 1 (old-b)", n)
			}
			if _, err := s.Load(ctx, "old-b"); err == nil {
				t.Fatal("old-b survived the purge")
			}
			for _, id := range []string{"old-a", "keep"} {
				h, err := s.Load(ctx, id)
				if err != nil {
					t.Fatalf("load %s: %v", id, err)
				}
				if h.Version != 2 || len(h.Messages) != 2 {
					t.Fatalf("%s after purge = version %d with %d messages, want 2", id, h.Version, len(h.Messages))
				}
			}
			if n, err := s.Purge(ctx, cut); err != nil || n != 0 {
				t.Fatalf("second purge = (%d, %v), want (0, nil)", n, err)
			}
			fresh := msg(types.RoleUser)
			fresh.Blocks = []types.Block{types.Text{Text: "fresh"}}
			if _, err := s.Append(ctx, "old-b", 0, fresh); err != nil {
				t.Fatalf("recreate old-b: %v", err)
			}
			h, err := s.Load(ctx, "old-b")
			if err != nil {
				t.Fatalf("load recreated old-b: %v", err)
			}
			if h.Version != 1 || len(h.Messages) != 1 {
				t.Fatalf("recreated old-b = version %d with %d messages, want 1", h.Version, len(h.Messages))
			}
			return
		}
		for _, id := range []string{"old-a", "keep", "old-b"} {
			if _, err := s.Append(ctx, id, 0, msg(types.RoleUser)); err != nil {
				t.Fatalf("append %s: %v", id, err)
			}
		}
		if _, err := s.Append(ctx, "keep", 1, msg(types.RoleAssistant)); err != nil {
			t.Fatalf("append keep v2: %v", err)
		}
		if _, err := s.Append(ctx, "old-a", 1, msg(types.RoleAssistant)); err != nil {
			t.Fatalf("append old-a v2: %v", err)
		}
		n, err := s.Purge(ctx, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatalf("purge all: %v", err)
		}
		if n != 3 {
			t.Fatalf("interleaved purge removed %d sessions, want 3", n)
		}
		for _, id := range []string{"old-a", "keep", "old-b"} {
			if _, err := s.Load(ctx, id); err == nil {
				t.Fatalf("%s survived the purge", id)
			}
			fresh := msg(types.RoleUser)
			fresh.Blocks = []types.Block{types.Text{Text: "fresh"}}
			if _, err := s.Append(ctx, id, 0, fresh); err != nil {
				t.Fatalf("recreate %s: %v", id, err)
			}
			h, err := s.Load(ctx, id)
			if err != nil {
				t.Fatalf("load recreated %s: %v", id, err)
			}
			if h.Version != 1 || len(h.Messages) != 1 {
				t.Fatalf("recreated %s = version %d with %d messages, want 1", id, h.Version, len(h.Messages))
			}
		}
		if n, err := s.Purge(ctx, time.Now().Add(-time.Hour)); err != nil || n != 0 {
			t.Fatalf("past purge = (%d, %v), want (0, nil)", n, err)
		}
	})

	t.Run("session_title_setter", func(t *testing.T) {
		ctx := sessionCtx()
		s := open(t, factory)
		ts, ok := s.(stores.SessionTitleSetter)
		if !ok {
			t.Skip("store does not implement SetGeneratedTitle")
		}
		if _, err := s.Append(ctx, "s-title", 0, msg(types.RoleUser)); err != nil {
			t.Fatalf("append: %v", err)
		}
		if _, err := ts.SetGeneratedTitle(context.Background(), "s-title", "gen"); !errors.Is(err, types.ErrNoPrincipal) {
			t.Fatalf("SetGeneratedTitle without principal = %v, want ErrNoPrincipal", err)
		}
		changed, err := ts.SetGeneratedTitle(ctx, "s-title", "Generated")
		if err != nil {
			t.Fatalf("SetGeneratedTitle: %v", err)
		}
		if !changed {
			t.Fatal("SetGeneratedTitle on an untitled session reported no change")
		}
		changed, err = ts.SetGeneratedTitle(ctx, "s-title", "Generated again")
		if err != nil {
			t.Fatalf("second SetGeneratedTitle: %v", err)
		}
		if changed {
			t.Fatal("second SetGeneratedTitle overwrote the locked title")
		}

		idx, ok := s.(stores.SessionIndex)
		if !ok {
			return
		}
		if _, err := s.Append(ctx, "s-renamed", 0, msg(types.RoleUser)); err != nil {
			t.Fatalf("append s-renamed: %v", err)
		}
		title := "User Title"
		if err := idx.UpdateSession(ctx, "s-renamed", stores.SessionPatch{Title: &title}); err != nil {
			t.Fatalf("UpdateSession rename: %v", err)
		}
		changed, err = ts.SetGeneratedTitle(ctx, "s-renamed", "Late generation")
		if err != nil {
			t.Fatalf("SetGeneratedTitle after rename: %v", err)
		}
		if changed {
			t.Fatal("SetGeneratedTitle overwrote a user rename")
		}
		metas, _, err := idx.Sessions(ctx, suiteOwner(), stores.SessionQuery{Limit: 10})
		if err != nil {
			t.Fatalf("Sessions: %v", err)
		}
		generated, ok := findSessionMeta(metas, "s-title")
		if !ok || generated.Title != "Generated" || !generated.TitleLocked {
			t.Fatalf("s-title meta = %+v (found %v), want title Generated locked", generated, ok)
		}
		renamed, ok := findSessionMeta(metas, "s-renamed")
		if !ok || renamed.Title != "User Title" || !renamed.TitleLocked {
			t.Fatalf("s-renamed meta = %+v (found %v), want title User Title locked", renamed, ok)
		}
	})

	t.Run("err_no_principal", func(t *testing.T) {
		s := open(t, factory)
		bg := context.Background()
		idx, hasIndex := s.(stores.SessionIndex)
		ts, hasTitle := s.(stores.SessionTitleSetter)
		ctrl, hasControl := s.(SessionController)
		if !hasIndex && !hasTitle && !hasControl {
			t.Skip("store exposes no principal-checked optional surface")
		}
		if hasTitle {
			if _, err := ts.SetGeneratedTitle(bg, "s-missing", "t"); !errors.Is(err, types.ErrNoPrincipal) {
				t.Fatalf("SetGeneratedTitle without principal = %v, want ErrNoPrincipal", err)
			}
		}
		if hasIndex {
			if _, _, err := idx.Sessions(bg, suiteOwner(), stores.SessionQuery{}); !errors.Is(err, types.ErrNoPrincipal) {
				t.Fatalf("Sessions without principal = %v, want ErrNoPrincipal", err)
			}
			if err := idx.UpdateSession(bg, "s-missing", stores.SessionPatch{}); !errors.Is(err, types.ErrNoPrincipal) {
				t.Fatalf("UpdateSession without principal = %v, want ErrNoPrincipal", err)
			}
		}
		if hasControl {
			if _, err := ctrl.Control(bg, "s-missing"); !errors.Is(err, types.ErrNoPrincipal) {
				t.Fatalf("Control without principal = %v, want ErrNoPrincipal", err)
			}
			if err := ctrl.SetControl(bg, "s-missing", stores.ControlHuman); !errors.Is(err, types.ErrNoPrincipal) {
				t.Fatalf("SetControl without principal = %v, want ErrNoPrincipal", err)
			}
		}
	})

	t.Run("stores.control-in-session-index", func(t *testing.T) {
		ctx := sessionCtx()
		s := open(t, factory)
		idx, ok := s.(stores.SessionIndex)
		if !ok {
			t.Skip("store does not implement SessionIndex")
		}
		ctrl, ok := s.(SessionController)
		if !ok {
			t.Skip("store does not implement Control/SetControl")
		}
		for _, id := range []string{"s-agent", "s-handoff", "s-human"} {
			if _, err := s.Append(ctx, id, 0, msg(types.RoleUser)); err != nil {
				t.Fatalf("append %s: %v", id, err)
			}
		}
		got, err := ctrl.Control(ctx, "s-agent")
		if err != nil {
			t.Fatalf("Control fresh: %v", err)
		}
		if got != stores.ControlAgent {
			t.Fatalf("fresh session control = %v, want ControlAgent", got)
		}
		agentFilter := stores.ControlAgent
		metas, _, err := idx.Sessions(ctx, suiteOwner(), stores.SessionQuery{Control: &agentFilter, Limit: 10})
		if err != nil {
			t.Fatalf("Sessions(ControlAgent): %v", err)
		}
		if len(metas) != 3 {
			t.Fatalf("ControlAgent filter returned %d sessions, want 3", len(metas))
		}
		if err := ctrl.SetControl(ctx, "s-handoff", stores.ControlHandoffRequested); err != nil {
			t.Fatalf("SetControl handoff: %v", err)
		}
		if err := ctrl.SetControl(ctx, "s-human", stores.ControlHuman); err != nil {
			t.Fatalf("SetControl human: %v", err)
		}
		if got, err := ctrl.Control(ctx, "s-human"); err != nil || got != stores.ControlHuman {
			t.Fatalf("Control after SetControl = (%v, %v), want ControlHuman", got, err)
		}
		metas, _, err = idx.Sessions(ctx, suiteOwner(), stores.SessionQuery{Control: &agentFilter, Limit: 10})
		if err != nil {
			t.Fatalf("Sessions(ControlAgent) after moves: %v", err)
		}
		if len(metas) != 1 || metas[0].ID != "s-agent" {
			t.Fatalf("ControlAgent filter = %+v, want only s-agent", metas)
		}
		handoff := stores.ControlHandoffRequested
		metas, _, err = idx.Sessions(ctx, suiteOwner(), stores.SessionQuery{Control: &handoff, Limit: 10})
		if err != nil {
			t.Fatalf("Sessions(handoff): %v", err)
		}
		if len(metas) != 1 || metas[0].ID != "s-handoff" {
			t.Fatalf("ControlHandoffRequested filter = %+v, want only s-handoff", metas)
		}
		if err := ctrl.SetControl(ctx, "s-handoff", stores.ControlHuman); err != nil {
			t.Fatalf("SetControl handoff->human: %v", err)
		}
		metas, _, err = idx.Sessions(ctx, suiteOwner(), stores.SessionQuery{Control: &handoff, Limit: 10})
		if err != nil {
			t.Fatalf("Sessions(handoff) after clear: %v", err)
		}
		if len(metas) != 0 {
			t.Fatalf("ControlHandoffRequested filter after clear = %+v, want none", metas)
		}
	})

	t.Run("stores.sessions-order-last-activity", func(t *testing.T) {
		ctx := sessionCtx()
		s := open(t, factory)
		idx, ok := s.(stores.SessionIndex)
		if !ok {
			t.Skip("store does not implement SessionIndex")
		}
		clk, hasClock := s.(SessionClock)
		for _, id := range []string{"a", "b", "c", "d"} {
			if _, err := s.Append(ctx, id, 0, msg(types.RoleUser)); err != nil {
				t.Fatalf("append %s: %v", id, err)
			}
			if hasClock {
				clk.Advance(time.Second)
			}
		}
		page1, cursor, err := idx.Sessions(ctx, suiteOwner(), stores.SessionQuery{Limit: 2})
		if err != nil {
			t.Fatalf("Sessions page 1: %v", err)
		}
		if len(page1) != 2 || page1[0].ID != "d" || page1[1].ID != "c" || cursor == "" {
			t.Fatalf("page 1 = %+v cursor %q, want [d c] with a cursor", page1, cursor)
		}
		page2, cursor2, err := idx.Sessions(ctx, suiteOwner(), stores.SessionQuery{Limit: 2, After: cursor})
		if err != nil {
			t.Fatalf("Sessions page 2: %v", err)
		}
		if len(page2) != 2 || page2[0].ID != "b" || page2[1].ID != "a" || cursor2 != "" {
			t.Fatalf("page 2 = %+v cursor %q, want [b a] terminal", page2, cursor2)
		}
		if hasClock {
			clk.Advance(time.Second)
		}
		if _, err := s.Append(ctx, "a", 1, msg(types.RoleAssistant)); err != nil {
			t.Fatalf("refresh a: %v", err)
		}
		top, _, err := idx.Sessions(ctx, suiteOwner(), stores.SessionQuery{Limit: 2})
		if err != nil {
			t.Fatalf("Sessions after refresh: %v", err)
		}
		if len(top) != 2 || top[0].ID != "a" || top[1].ID != "d" {
			t.Fatalf("top after refresh = %+v, want [a d]", top)
		}
		if !hasClock {
			return
		}
		s2 := open(t, factory)
		idx2 := s2.(stores.SessionIndex)
		for _, id := range []string{"b", "a", "c"} {
			if _, err := s2.Append(ctx, id, 0, msg(types.RoleUser)); err != nil {
				t.Fatalf("append %s: %v", id, err)
			}
		}
		tie1, tieCursor, err := idx2.Sessions(ctx, suiteOwner(), stores.SessionQuery{Limit: 2})
		if err != nil {
			t.Fatalf("Sessions tie page 1: %v", err)
		}
		if len(tie1) != 2 || tie1[0].ID != "a" || tie1[1].ID != "b" || tieCursor == "" {
			t.Fatalf("tie page 1 = %+v cursor %q, want [a b] by id", tie1, tieCursor)
		}
		tie2, tieCursor2, err := idx2.Sessions(ctx, suiteOwner(), stores.SessionQuery{Limit: 2, After: tieCursor})
		if err != nil {
			t.Fatalf("Sessions tie page 2: %v", err)
		}
		if len(tie2) != 1 || tie2[0].ID != "c" || tieCursor2 != "" {
			t.Fatalf("tie page 2 = %+v cursor %q, want [c] terminal", tie2, tieCursor2)
		}
	})

	t.Run("deleted-child-cascade", func(t *testing.T) {
		ctx := sessionCtx()
		s := open(t, factory)
		linker, ok := s.(SessionLinker)
		if !ok {
			t.Skip("store does not implement Link")
		}
		for _, id := range []string{"p", "c", "g", "sh", "x", "y"} {
			if _, err := s.Append(ctx, id, 0, msg(types.RoleUser)); err != nil {
				t.Fatalf("append %s: %v", id, err)
			}
		}
		if err := linker.Link(ctx, "p", "c", stores.SessionChild); err != nil {
			t.Fatalf("Link p->c: %v", err)
		}
		if err := linker.Link(ctx, "c", "g", stores.SessionChild); err != nil {
			t.Fatalf("Link c->g: %v", err)
		}
		if err := linker.Link(ctx, "p", "sh", stores.SessionShadow); err != nil {
			t.Fatalf("Link p->sh: %v", err)
		}
		if err := linker.Link(ctx, "x", "y", stores.SessionChild); err != nil {
			t.Fatalf("Link x->y: %v", err)
		}
		if err := linker.Link(ctx, "y", "x", stores.SessionChild); err == nil {
			t.Fatal("Link accepted a cycle")
		}
		if err := s.Delete(ctx, "c"); err != nil {
			t.Fatalf("Delete child c: %v", err)
		}
		for _, id := range []string{"c", "g"} {
			if _, err := s.Load(ctx, id); err == nil {
				t.Fatalf("%s survived the child delete cascade", id)
			}
		}
		for _, id := range []string{"p", "sh"} {
			if _, err := s.Load(ctx, id); err != nil {
				t.Fatalf("load %s after deleting child: %v", id, err)
			}
		}
		if err := s.Delete(ctx, "p"); err != nil {
			t.Fatalf("Delete parent p after a deleted child: %v", err)
		}
		for _, id := range []string{"p", "sh"} {
			if _, err := s.Load(ctx, id); err == nil {
				t.Fatalf("%s survived the parent delete cascade", id)
			}
		}
	})
}

func open(t *testing.T, factory SessionLogFactory) SessionLogStore {
	t.Helper()
	s, err := factory(context.Background())
	if err != nil {
		t.Fatalf("factory: %v", err)
	}
	return s
}

func ctx() context.Context { return context.Background() }

func msg(r types.Role) types.Message {
	return types.Message{Role: r, Blocks: []types.Block{types.Text{Text: "hi"}}}
}
