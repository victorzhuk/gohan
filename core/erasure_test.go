package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	corepermission "github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/permission"
)

func erasePrincipal(ctx context.Context) (types.Principal, bool) {
	return types.PrincipalFrom(ctx)
}

func eraseCtx(tenant, subject string) context.Context {
	return types.WithPrincipal(context.Background(),
		types.Principal{Tenant: tenant, Subject: subject,
			Scopes: []string{"session:read", "session:write", "session:hold"}})
}

type eraseStores struct {
	stack    *Stack
	sessions *stores.MemorySessionLog
	runs     *stores.MemoryRuns
	events   *stores.MemoryEventLog
	cps      *stores.MemoryCheckpoints
	maps     *stores.MemoryRedactionMaps
	outputs  *stores.MemoryOutputs
	notes    *stores.MemoryNotes
	audit    *stores.MemoryAuditLog
}

func newEraseStores() *eraseStores {
	f := &eraseStores{
		outputs: stores.NewMemoryOutputs(),
		notes:   &stores.MemoryNotes{},
		audit:   stores.NewMemoryAuditLog(),
	}
	f.sessions = stores.NewMemorySessionLog(
		stores.WithSessionPrincipals(erasePrincipal),
		stores.WithSessionAudit(f.audit),
		stores.WithSessionDependents(f.outputs, f.notes),
	)
	f.runs = stores.NewMemoryRuns()
	f.events = stores.NewMemoryEventLog()
	f.cps = stores.NewMemoryCheckpoints()
	f.maps = stores.NewMemoryRedactionMaps()
	f.stack = &Stack{
		logger: slog.New(slog.DiscardHandler),
		stores: stores.Stores{
			SessionLog:    f.sessions,
			Runs:          f.runs,
			Checkpoints:   f.cps,
			OutputStore:   f.outputs,
			EventLog:      f.events,
			Notes:         f.notes,
			RedactionMaps: f.maps,
		},
	}
	return f
}

func (f *eraseStores) seedSession(t *testing.T, ctx context.Context, sessionID string, msgs ...types.Message) {
	t.Helper()
	if _, err := f.sessions.Append(ctx, sessionID, 0, msgs...); err != nil {
		t.Fatalf("seed session %s: %v", sessionID, err)
	}
}

func (f *eraseStores) seedRun(t *testing.T, ctx context.Context, sessionID, runID string) {
	t.Helper()
	if _, err := f.runs.Start(ctx, stores.Run{SessionID: sessionID, RunID: runID, RootRunID: runID}, time.Hour); err != nil {
		t.Fatalf("seed run %s: %v", runID, err)
	}
}

func (f *eraseStores) seedEvent(t *testing.T, ctx context.Context, runID string) {
	t.Helper()
	if err := f.events.Append(ctx, runID, stores.Event{Payload: types.TextDelta{Turn: 1, Delta: "hi"}}); err != nil {
		t.Fatalf("seed event: %v", err)
	}
}

func (f *eraseStores) seedCheckpoint(t *testing.T, ctx context.Context, sessionID, runID string) types.ResumeToken {
	t.Helper()
	tok, err := f.cps.Put(ctx, stores.Checkpoint{RunID: runID, SessionID: sessionID,
		Data: []byte(`{"turn":1,"Ref":"blob-checkpoint"}`)})
	if err != nil {
		t.Fatalf("seed checkpoint: %v", err)
	}
	return tok
}

func (f *eraseStores) seedMap(t *testing.T, ctx context.Context, sessionID string) {
	t.Helper()
	if err := f.maps.Put(ctx, "t1", sessionID, types.RedactionMap{
		Entries: map[string]types.Entity{"tok": {Kind: types.EntityPerson, Value: "Anna Petrova"}},
	}); err != nil {
		t.Fatalf("seed map: %v", err)
	}
}

func TestEraseSubject(t *testing.T) {
	t.Run("redaction.erasure", func(t *testing.T) {
		f := newEraseStores()
		ctx := eraseCtx("t1", "u1")
		f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser})
		f.seedSession(t, ctx, "s2", types.Message{Role: types.RoleUser})
		f.seedRun(t, ctx, "s1", "r1")
		f.seedEvent(t, ctx, "r1")
		f.seedCheckpoint(t, ctx, "s1", "r1")
		f.seedMap(t, ctx, "s1")
		f.seedMap(t, ctx, "s2")

		grants := permission.NewMemoryGrantStore(time.Now)
		f.stack.approvalGrants = grants
		putGrant := func(pctx context.Context, session string) {
			t.Helper()
			if err := grants.Put(pctx, session, corepermission.Grant{
				Tool:      "deploy_prod",
				Subject:   "op",
				ExpiresAt: time.Now().Add(time.Hour),
			}); err != nil {
				t.Fatalf("seed grant %s: %v", session, err)
			}
		}
		putGrant(ctx, "s1")
		putGrant(ctx, "s2")
		f.seedSession(t, eraseCtx("t1", "u2"), "s3", types.Message{Role: types.RoleUser})
		putGrant(eraseCtx("t1", "u2"), "s3")

		report, err := f.stack.EraseSubject(ctx, "t1", "u1")
		if err != nil {
			t.Fatalf("erase: %v", err)
		}
		if report.Sessions != 2 || report.Entries != 2 {
			t.Fatalf("report = %+v", report)
		}
		if _, err := f.sessions.Load(eraseCtx("t1", "u1"), "s1"); !errors.Is(err, stores.ErrSessionNotFound) {
			t.Fatalf("session s1 survived: %v", err)
		}
		if _, err := f.runs.ByID(context.Background(), "r1"); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("run survived: %v", err)
		}
		events := 0
		for _, err := range f.events.Read(context.Background(), "r1", 0) {
			if err != nil {
				t.Fatalf("read events: %v", err)
			}
			events++
		}
		if events != 0 {
			t.Fatalf("events survived: %d", events)
		}
		if _, _, err := f.cps.PendingInput(context.Background(), "r1"); err == nil {
			t.Fatal("checkpoint survived")
		}
		if _, err := f.maps.Get(context.Background(), "t1", "s1"); !errors.Is(err, stores.ErrRedactionMapNotFound) {
			t.Fatalf("map survived: %v", err)
		}
		var kinds []stores.AuditKind
		for r, err := range f.audit.Read(context.Background(), "s1") {
			if err != nil {
				t.Fatalf("read audit: %v", err)
			}
			kinds = append(kinds, r.Kind)
		}
		if !slices.Contains(kinds, stores.AuditErasure) {
			t.Fatalf("audit kinds = %v, want erasure record", kinds)
		}
		if _, ok, _ := grants.Find(context.Background(), "s1", "deploy_prod", "", "op"); ok {
			t.Fatal("grant for erased s1 survived")
		}
		if _, ok, _ := grants.Find(context.Background(), "s2", "deploy_prod", "", "op"); ok {
			t.Fatal("grant for erased s2 survived")
		}
		if _, ok, _ := grants.Find(context.Background(), "s3", "deploy_prod", "", "op"); !ok {
			t.Fatal("another subject's grant in s3 lost")
		}
	})

	t.Run("redaction.erasure-covers-notes", func(t *testing.T) {
		f := newEraseStores()
		own := eraseCtx("t1", "u1")
		other := eraseCtx("t1", "u2")
		f.seedSession(t, own, "s1")
		f.seedSession(t, other, "s2")
		ownSessionKey := stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: "s1"}
		otherSessionKey := stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u2", Session: "s2"}
		if _, err := f.notes.Write(own, ownSessionKey, 0, "own session notes"); err != nil {
			t.Fatalf("write own notes: %v", err)
		}
		if _, err := f.notes.Write(other, otherSessionKey, 0, "other session notes"); err != nil {
			t.Fatalf("write other notes: %v", err)
		}
		ownSubjectKey := stores.NotesKey{Scope: stores.ScopeSubject, Tenant: "t1", Subject: "u1"}
		otherSubjectKey := stores.NotesKey{Scope: stores.ScopeSubject, Tenant: "t1", Subject: "u2"}
		if err := f.notes.Put(own, ownSubjectKey, stores.MemoryEntry{ID: "m1", Value: json.RawMessage(`{"fact":"u1"}`)}); err != nil {
			t.Fatalf("put own memory: %v", err)
		}
		if err := f.notes.Put(other, otherSubjectKey, stores.MemoryEntry{ID: "m2", Value: json.RawMessage(`{"fact":"u2"}`)}); err != nil {
			t.Fatalf("put other memory: %v", err)
		}

		report, err := f.stack.EraseSubject(own, "t1", "u1")
		if err != nil {
			t.Fatalf("erase: %v", err)
		}
		if !slices.Contains(report.Memory, "m1") {
			t.Fatalf("report.Memory = %v, want m1", report.Memory)
		}
		bctx := context.Background()
		if notes, version, err := f.notes.Read(bctx, ownSessionKey); err != nil || notes != "" || version != 0 {
			t.Fatalf("own session notes survived: notes=%q version=%d err=%v", notes, version, err)
		}
		if entries, err := f.notes.Entries(bctx, ownSubjectKey); err != nil || len(entries) != 0 {
			t.Fatalf("own subject memory survived: %v %v", entries, err)
		}
		if notes, _, err := f.notes.Read(bctx, otherSessionKey); err != nil || notes != "other session notes" {
			t.Fatalf("other session notes removed: notes=%q err=%v", notes, err)
		}
		entries, err := f.notes.Entries(bctx, otherSubjectKey)
		if err != nil || len(entries) != 1 || entries[0].ID != "m2" {
			t.Fatalf("other subject memory damaged: %v %v", entries, err)
		}
	})

	t.Run("redaction.erase-removes-blobs", func(t *testing.T) {
		f := newEraseStores()
		own := eraseCtx("t1", "u1")
		other := eraseCtx("t1", "u2")
		f.seedSession(t, own, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginUser}}, Blob: types.Blob{Ref: "blob-exclusive"}},
		}})
		f.seedSession(t, other, "s2")
		shared := []types.Block{types.Text{Text: "shared payload"}}
		exclusive := []types.Block{types.Text{Text: "exclusive payload"}}
		refShared, err := f.outputs.Put(own, types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1", Subject: "u1"}}, shared)
		if err != nil {
			t.Fatalf("put shared: %v", err)
		}
		if _, err := f.outputs.Put(other, types.RunInfo{SessionID: "s2", Principal: types.Principal{Tenant: "t1", Subject: "u2"}}, shared); err != nil {
			t.Fatalf("put shared copy: %v", err)
		}
		refExclusive, err := f.outputs.Put(own, types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1", Subject: "u1"}}, exclusive)
		if err != nil {
			t.Fatalf("put exclusive: %v", err)
		}

		report, err := f.stack.EraseSubject(own, "t1", "u1")
		if err != nil {
			t.Fatalf("erase: %v", err)
		}
		bctx := context.Background()
		if _, err := f.outputs.Get(bctx, refExclusive); !errors.Is(err, stores.ErrOutputNotFound) {
			t.Fatalf("exclusive ref survived: %v", err)
		}
		if _, err := f.outputs.Get(bctx, refShared); err != nil {
			t.Fatalf("shared ref removed: %v", err)
		}
		if !slices.Contains(report.BlobRefs, "blob-exclusive") {
			t.Fatalf("report.BlobRefs = %v, want history blob ref", report.BlobRefs)
		}
	})

	t.Run("redaction.erase-removes-memory", func(t *testing.T) {
		f := newEraseStores()
		ctx := eraseCtx("t1", "u1")
		f.seedSession(t, ctx, "s1")
		subjectKey := stores.NotesKey{Scope: stores.ScopeSubject, Tenant: "t1", Subject: "u1"}
		sessionKey := stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: "s1"}
		value, _ := json.Marshal("remembers the booking")
		if err := f.notes.Put(ctx, subjectKey, stores.MemoryEntry{ID: "mem-subject", Value: value}); err != nil {
			t.Fatalf("seed subject memory: %v", err)
		}
		if err := f.notes.Put(ctx, sessionKey, stores.MemoryEntry{ID: "mem-session", Value: value}); err != nil {
			t.Fatalf("seed session memory: %v", err)
		}

		report, err := f.stack.EraseSubject(ctx, "t1", "u1")
		if err != nil {
			t.Fatalf("erase: %v", err)
		}
		if got, err := f.notes.Entries(context.Background(), sessionKey); err != nil || len(got) != 0 {
			t.Fatalf("session memory survived: %v %v", got, err)
		}
		if got, err := f.notes.Entries(context.Background(), subjectKey); err != nil || len(got) != 0 {
			t.Fatalf("subject memory survived: %v %v", got, err)
		}
		if !slices.Equal(report.Memory, []string{"mem-subject"}) {
			t.Fatalf("report.Memory = %v", report.Memory)
		}
	})

	t.Run("redaction.erasure-resumes-after-failure", func(t *testing.T) {
		f := newEraseStores()
		ctx := eraseCtx("t1", "u1")
		f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser})
		f.seedRun(t, ctx, "s1", "r1")
		f.seedEvent(t, ctx, "r1")
		f.seedCheckpoint(t, ctx, "s1", "r1")
		f.seedMap(t, ctx, "s1")
		grants := &flakyGrantEraser{MemoryGrantStore: permission.NewMemoryGrantStore(time.Now), failures: 1}
		f.stack.approvalGrants = grants
		if err := grants.Put(ctx, "s1", corepermission.Grant{Tool: "deploy_prod", Subject: "op", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
			t.Fatalf("seed grant: %v", err)
		}

		if _, err := f.stack.EraseSubject(ctx, "t1", "u1"); err == nil || !strings.Contains(err.Error(), "erase grants:") {
			t.Fatalf("first erase err = %v, want the grant wrap", err)
		}
		report, err := f.stack.EraseSubject(ctx, "t1", "u1")
		if err != nil {
			t.Fatalf("second erase: %v", err)
		}
		if report.Sessions != 1 || report.Grants != 1 || report.Entries != 1 {
			t.Fatalf("retry report = %+v, want the interrupted erasure completed", report)
		}
		bctx := context.Background()
		if _, err := f.runs.ByID(bctx, "r1"); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("run survived: %v", err)
		}
		if _, _, err := f.cps.PendingInput(bctx, "r1"); err == nil {
			t.Fatal("checkpoint survived")
		}
		if _, err := f.maps.Get(bctx, "t1", "s1"); !errors.Is(err, stores.ErrRedactionMapNotFound) {
			t.Fatalf("map survived: %v", err)
		}
	})

	t.Run("redaction.erasure-refuses-unerasable-grants", func(t *testing.T) {
		f := newEraseStores()
		ctx := eraseCtx("t1", "u1")
		f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser})
		f.stack.approvalGrants = grantStoreWithoutEraser{store: permission.NewMemoryGrantStore(time.Now)}
		_, err := f.stack.EraseSubject(ctx, "t1", "u1")
		if !errors.Is(err, types.ErrErasureUnsupported) || !strings.Contains(err.Error(), "grants store cannot erase") {
			t.Fatalf("err = %v, want the grant-store refusal", err)
		}
		if _, lerr := f.sessions.Load(ctx, "s1"); lerr != nil {
			t.Fatalf("refused erasure removed the session: %v", lerr)
		}
	})

	t.Run("redaction.erasure-reports-archived-blobs", func(t *testing.T) {
		f := newEraseStores()
		ctx := eraseCtx("t1", "u1")
		f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{Blob: types.Blob{Ref: "blob-archived"}},
		}})
		archived := true
		if err := f.sessions.UpdateSession(ctx, "s1", stores.SessionPatch{Archived: &archived}); err != nil {
			t.Fatalf("archive s1: %v", err)
		}
		report, err := f.stack.EraseSubject(ctx, "t1", "u1")
		if err != nil {
			t.Fatalf("erase: %v", err)
		}
		if !slices.Contains(report.BlobRefs, "blob-archived") {
			t.Fatalf("report.BlobRefs = %v, want the archived session's ref", report.BlobRefs)
		}
	})

	t.Run("redaction.erasure-reports-grants", func(t *testing.T) {
		f := newEraseStores()
		ctx := eraseCtx("t1", "u1")
		f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser})
		f.seedSession(t, ctx, "s2", types.Message{Role: types.RoleUser})
		other := eraseCtx("t1", "u2")
		f.seedSession(t, other, "s3", types.Message{Role: types.RoleUser})
		grants := permission.NewMemoryGrantStore(time.Now)
		f.stack.approvalGrants = grants
		put := func(pctx context.Context, session, subject string) {
			t.Helper()
			if err := grants.Put(pctx, session, corepermission.Grant{Tool: "deploy_prod", Subject: subject, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
				t.Fatalf("seed grant %s: %v", session, err)
			}
		}
		put(ctx, "s1", "op")
		put(ctx, "s1", "op")
		put(ctx, "s2", "op")
		put(other, "s3", "op2")

		report, err := f.stack.EraseSubject(ctx, "t1", "u1")
		if err != nil {
			t.Fatalf("erase: %v", err)
		}
		if report.Grants != 3 {
			t.Fatalf("report.Grants = %d, want 3", report.Grants)
		}
		if _, ok, _ := grants.Find(context.Background(), "s3", "deploy_prod", "", "op2"); !ok {
			t.Fatal("another subject's grant lost")
		}
	})

	t.Run("redaction.erasure-resumes-after-events-failure", func(t *testing.T) {
		f := newEraseStores()
		ctx := eraseCtx("t1", "u1")
		f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser})
		f.seedSession(t, ctx, "s2", types.Message{Role: types.RoleUser})
		lease, err := f.runs.Start(ctx, stores.Run{SessionID: "s1", RunID: "r1", RootRunID: "r1"}, time.Hour)
		if err != nil {
			t.Fatalf("seed run r1: %v", err)
		}
		if err := f.runs.Finish(ctx, lease, stores.Finished, nil, ""); err != nil {
			t.Fatalf("finish run r1: %v", err)
		}
		f.seedRun(t, ctx, "s1", "r2")
		f.seedEvent(t, ctx, "r1")
		f.seedEvent(t, ctx, "r2")
		f.seedRun(t, ctx, "s2", "r3")
		f.seedEvent(t, ctx, "r3")
		hold := "legal"
		if err := f.sessions.UpdateSession(ctx, "s2", stores.SessionPatch{Hold: &hold}); err != nil {
			t.Fatalf("hold s2: %v", err)
		}
		flaky := &flakyEventEraser{MemoryEventLog: f.events, failures: 1}
		f.stack.stores.EventLog = flaky

		if _, err := f.stack.EraseSubject(ctx, "t1", "u1"); err == nil || !strings.Contains(err.Error(), "erase events") {
			t.Fatalf("first erase err = %v, want the event erasure failure", err)
		}
		// The interrupted call recorded s1 with r1 and r2; the held s2
		// stayed outside the run ids.
		if _, err := f.runs.ByID(context.Background(), "r3"); err != nil {
			t.Fatalf("held s2's run damaged: %v", err)
		}

		report, err := f.stack.EraseSubject(ctx, "t1", "u1")
		if err != nil {
			t.Fatalf("second erase: %v", err)
		}
		if report.Sessions != 1 {
			t.Fatalf("report.Sessions = %d, want the resumed s1", report.Sessions)
		}
		for _, runID := range []string{"r1", "r2"} {
			for _, err := range f.events.Read(context.Background(), runID, 0) {
				if err != nil {
					t.Fatalf("read events of %s: %v", runID, err)
				}
				t.Fatalf("events of %s survived the resumed erasure", runID)
			}
		}
		pending, err := f.runs.EraseSessions(context.Background(), []string{"s1"})
		if err != nil {
			t.Fatalf("run record check: %v", err)
		}
		if len(pending) != 0 {
			t.Fatalf("run record held %v after the resumed erasure", pending)
		}
		if _, err := f.runs.ByID(context.Background(), "r3"); err != nil {
			t.Fatalf("held s2's run lost: %v", err)
		}
		events := 0
		for _, err := range f.events.Read(context.Background(), "r3", 0) {
			if err != nil {
				t.Fatalf("read events of r3: %v", err)
			}
			events++
		}
		if events != 1 {
			t.Fatalf("held s2's events = %d, want 1", events)
		}

		third, err := f.stack.EraseSubject(ctx, "t1", "u1")
		if err != nil {
			t.Fatalf("third erase: %v", err)
		}
		if third.Sessions != 0 {
			t.Fatalf("third report.Sessions = %d, want 0", third.Sessions)
		}
	})

	t.Run("identity.erase-requires-dedicated-scope", func(t *testing.T) {
		f := newEraseStores()
		owner := eraseCtx("t1", "u1")
		f.seedSession(t, owner, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{Blob: types.Blob{Ref: "blob-dependent"}},
		}})
		f.seedRun(t, owner, "s1", "r1")
		f.seedEvent(t, owner, "r1")
		f.seedCheckpoint(t, owner, "s1", "r1")
		f.seedMap(t, owner, "s1")
		grants := permission.NewMemoryGrantStore(time.Now)
		f.stack.approvalGrants = grants
		if err := grants.Put(owner, "s1", corepermission.Grant{
			Tool: "deploy_prod", Subject: "op", ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			t.Fatalf("seed grant: %v", err)
		}
		sessionKey := stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: "s1"}
		if _, err := f.notes.Write(owner, sessionKey, 0, "dependent notes"); err != nil {
			t.Fatalf("seed session notes: %v", err)
		}
		subjectKey := stores.NotesKey{Scope: stores.ScopeSubject, Tenant: "t1", Subject: "u1"}
		if err := f.notes.Put(owner, subjectKey, stores.MemoryEntry{ID: "mem-dependent", Value: json.RawMessage(`{"fact":"survives"}`)}); err != nil {
			t.Fatalf("seed subject memory: %v", err)
		}
		outRef, err := f.outputs.Put(owner, types.RunInfo{SessionID: "s1", Principal: types.Principal{Tenant: "t1", Subject: "u1"}}, []types.Block{types.Text{Text: "dependent output"}})
		if err != nil {
			t.Fatalf("seed output: %v", err)
		}

		survives := func(label string) {
			t.Helper()
			if _, err := f.sessions.Load(owner, "s1"); err != nil {
				t.Fatalf("%s: session removed: %v", label, err)
			}
			if _, err := f.runs.ByID(context.Background(), "r1"); err != nil {
				t.Fatalf("%s: run removed: %v", label, err)
			}
			events := 0
			for _, err := range f.events.Read(context.Background(), "r1", 0) {
				if err != nil {
					t.Fatalf("%s: read events: %v", label, err)
				}
				events++
			}
			if events != 1 {
				t.Fatalf("%s: events = %d, want 1", label, events)
			}
			if _, _, err := f.cps.PendingInput(context.Background(), "r1"); err != nil {
				t.Fatalf("%s: checkpoint removed: %v", label, err)
			}
			if _, err := f.maps.Get(context.Background(), "t1", "s1"); err != nil {
				t.Fatalf("%s: redaction map removed: %v", label, err)
			}
			if _, ok, err := grants.Find(context.Background(), "s1", "deploy_prod", "", "op"); err != nil || !ok {
				t.Fatalf("%s: grant removed: ok=%v err=%v", label, ok, err)
			}
			if notes, _, err := f.notes.Read(context.Background(), sessionKey); err != nil || notes != "dependent notes" {
				t.Fatalf("%s: session notes damaged: notes=%q err=%v", label, notes, err)
			}
			if entries, err := f.notes.Entries(context.Background(), subjectKey); err != nil || len(entries) != 1 || entries[0].ID != "mem-dependent" {
				t.Fatalf("%s: subject memory damaged: %v %v", label, entries, err)
			}
			if _, err := f.outputs.Get(context.Background(), outRef); err != nil {
				t.Fatalf("%s: output removed: %v", label, err)
			}
		}

		readOnly := types.WithPrincipal(context.Background(), types.Principal{
			Tenant: "t1", Subject: "ops", Scopes: []string{types.ScopeSessionRead},
		})
		if _, err := f.stack.EraseSubject(readOnly, "t1", "u1"); !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("read-scope erase err = %v, want ErrSessionForbidden", err)
		}
		survives("read-scope refusal")
		foreign := types.WithPrincipal(context.Background(), types.Principal{
			Tenant: "t2", Subject: "ops", Scopes: []string{types.ScopeSessionErase},
		})
		if _, err := f.stack.EraseSubject(foreign, "t1", "u1"); !errors.Is(err, types.ErrSessionForbidden) {
			t.Fatalf("cross-tenant erase err = %v, want ErrSessionForbidden", err)
		}
		survives("cross-tenant refusal")
		scoped := types.WithPrincipal(context.Background(), types.Principal{
			Tenant: "t1", Subject: "ops", Scopes: []string{types.ScopeSessionErase},
		})
		report, err := f.stack.EraseSubject(scoped, "t1", "u1")
		if err != nil {
			t.Fatalf("erase-scope erase: %v", err)
		}
		if report.Sessions != 1 {
			t.Fatalf("report.Sessions = %d, want 1", report.Sessions)
		}
		if _, err := f.sessions.Load(owner, "s1"); !errors.Is(err, stores.ErrSessionNotFound) {
			t.Fatalf("session survived erase-scope erasure: %v", err)
		}
	})

	t.Run("redaction.erasure-preflights-all-stores", func(t *testing.T) {
		cases := []struct {
			name       string
			breakStore func(*eraseStores)
		}{
			{"session log", func(f *eraseStores) {
				f.stack.stores.SessionLog = sessionLogWithoutEraser{SessionLog: f.sessions}
			}},
			{"runs", func(f *eraseStores) {
				f.stack.stores.Runs = runsWithoutEraser{Runs: f.runs}
			}},
			{"event log", func(f *eraseStores) {
				f.stack.stores.EventLog = eventLogWithoutEraser{EventLog: f.events}
			}},
			{"checkpoints", func(f *eraseStores) {
				f.stack.stores.Checkpoints = checkpointsWithoutEraser{Checkpoints: f.cps}
			}},
			{"output", func(f *eraseStores) {
				f.stack.stores.OutputStore = outputsWithoutEraser{OutputStore: f.outputs}
			}},
			{"notes", func(f *eraseStores) {
				f.stack.stores.Notes = notesWithoutEraser{NotesStore: f.notes}
			}},
			{"redaction maps", func(f *eraseStores) {
				f.stack.stores.RedactionMaps = redactionMapsWithoutEraser{RedactionMaps: f.maps}
			}},
			{"grants", func(f *eraseStores) {
				f.stack.approvalGrants = grantStoreWithoutEraser{store: permission.NewMemoryGrantStore(time.Now)}
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				f := newEraseStores()
				ctx := eraseCtx("t1", "u1")
				f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser})
				tc.breakStore(f)
				_, err := f.stack.EraseSubject(ctx, "t1", "u1")
				if !errors.Is(err, types.ErrErasureUnsupported) {
					t.Fatalf("erase err = %v, want ErrErasureUnsupported", err)
				}
				if !strings.Contains(err.Error(), tc.name+" store cannot erase") {
					t.Fatalf("erase err = %v, want the %s refusal", err, tc.name)
				}
				if _, lerr := f.sessions.Load(ctx, "s1"); lerr != nil {
					t.Fatalf("refused erasure removed the session: %v", lerr)
				}
			})
		}
		t.Run("absent stores skipped", func(t *testing.T) {
			f := newEraseStores()
			ctx := eraseCtx("t1", "u1")
			f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser})
			f.stack.stores.Runs = nil
			f.stack.stores.EventLog = nil
			f.stack.stores.Checkpoints = nil
			f.stack.stores.OutputStore = nil
			f.stack.stores.Notes = nil
			f.stack.stores.RedactionMaps = nil
			report, err := f.stack.EraseSubject(ctx, "t1", "u1")
			if err != nil {
				t.Fatalf("erase with absent stores: %v", err)
			}
			if report.Sessions != 1 {
				t.Fatalf("report.Sessions = %d, want 1", report.Sessions)
			}
		})
	})
}

func TestEraseSubjectPerSessionCalls(t *testing.T) {
	f := newEraseStores()
	ctx := eraseCtx("t1", "u1")
	for _, id := range []string{"s1", "s2", "s3"} {
		f.seedSession(t, ctx, id, types.Message{Role: types.RoleUser})
	}
	csLog := &erasureCountingLog{MemorySessionLog: f.sessions}
	csMaps := &erasureCountingMaps{MemoryRedactionMaps: f.maps}
	f.stack.stores.SessionLog = csLog
	f.stack.stores.RedactionMaps = csMaps

	report, err := f.stack.EraseSubject(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("erase: %v", err)
	}
	if report.Sessions != 3 {
		t.Fatalf("report.Sessions = %d, want 3", report.Sessions)
	}
	if csLog.loads != 0 || csMaps.gets != 0 || csMaps.deletes != 0 {
		t.Fatalf("per-session round trips: loads=%d gets=%d deletes=%d, want 0 each", csLog.loads, csMaps.gets, csMaps.deletes)
	}
}

func TestEraseCheckpointRefsBudget(t *testing.T) {
	cps := make([]stores.Checkpoint, 0, 4000)
	for i := range 4000 {
		cps = append(cps, stores.Checkpoint{Data: []byte(fmt.Sprintf(`{"Ref":"r%d"}`, i))})
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	refs := stores.CheckpointBlobRefs(cps)
	runtime.ReadMemStats(&after)
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 32<<20 {
		t.Fatalf("one checkpointBlobRefs call allocated %d bytes, want <= 32 MiB", grew)
	}
	if len(refs) != 4000 {
		t.Fatalf("refs = %d, want 4000", len(refs))
	}
}

// TestEraseSubjectRunCompletionRace drives concurrent subject erasures
// over one runs store against a completion of ids an earlier call
// captured, so the race detector sees the run record, its replay and the
// late clear together.
func TestEraseSubjectRunCompletionRace(t *testing.T) {
	ctx := eraseCtx("t1", "u1")
	other := eraseCtx("t1", "u2")
	f := newEraseStores()
	seed := func(pctx context.Context, session, run string) {
		f.seedSession(t, pctx, session, types.Message{Role: types.RoleUser})
		f.seedRun(t, pctx, session, run)
		f.seedEvent(t, ctx, run)
	}
	seed(ctx, "s1", "r1")
	seed(ctx, "s2", "r2")
	seed(other, "s3", "r3")

	// Capture u1's ids before any driver call: the late completion clears
	// only what it captured, never an id another erasure records meanwhile.
	late, err := f.runs.EraseSessions(context.Background(), []string{"s1"})
	if err != nil {
		t.Fatalf("late capture: %v", err)
	}
	if !slices.Equal(late, []string{"r1"}) {
		t.Fatalf("late = %v, want [r1]", late)
	}

	const rounds = 8
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range rounds {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if i%2 == 0 {
				if _, err := f.stack.EraseSubject(ctx, "t1", "u1"); err != nil {
					t.Errorf("erase u1: %v", err)
				}
				return
			}
			if _, err := f.stack.EraseSubject(other, "t1", "u2"); err != nil {
				t.Errorf("erase u2: %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if err := f.runs.CompleteRunErasure(context.Background(), late); err != nil {
		t.Fatalf("late completion: %v", err)
	}
	bctx := context.Background()
	for _, runID := range []string{"r1", "r2", "r3"} {
		if _, err := f.runs.ByID(bctx, runID); !errors.Is(err, stores.ErrRunNotFound) {
			t.Fatalf("run %s survived: %v", runID, err)
		}
		events := 0
		for _, err := range f.events.Read(bctx, runID, 0) {
			if err != nil {
				t.Fatalf("read events of %s: %v", runID, err)
			}
			events++
		}
		if events != 0 {
			t.Fatalf("events of %s survived: %d", runID, events)
		}
	}
	pending, err := f.runs.EraseSessions(bctx, []string{"s1", "s2", "s3"})
	if err != nil {
		t.Fatalf("record check: %v", err)
	}
	if len(pending) != 0 {
		t.Fatalf("run record held %v after every completion", pending)
	}
}

type flakyGrantEraser struct {
	*permission.MemoryGrantStore
	failures int
}

func (s *flakyGrantEraser) EraseSessions(ctx context.Context, sessionIDs []string) (int, error) {
	if s.failures > 0 {
		s.failures--
		return 0, errors.New("boom")
	}
	return s.MemoryGrantStore.EraseSessions(ctx, sessionIDs)
}

type flakyEventEraser struct {
	*stores.MemoryEventLog
	failures int
}

func (s *flakyEventEraser) EraseRuns(ctx context.Context, runIDs []string) (int, error) {
	if s.failures > 0 {
		s.failures--
		return 0, errors.New("boom")
	}
	return s.MemoryEventLog.EraseRuns(ctx, runIDs)
}

// grantStoreWithoutEraser satisfies only the GrantStore interface, so the
// erasure must refuse it instead of silently skipping the grants.
type grantStoreWithoutEraser struct {
	store *permission.MemoryGrantStore
}

func (s grantStoreWithoutEraser) Put(ctx context.Context, sessionID string, g corepermission.Grant) error {
	return s.store.Put(ctx, sessionID, g)
}

func (s grantStoreWithoutEraser) Find(ctx context.Context, sessionID, tool string, fp stores.Fingerprint, subject string) (corepermission.Grant, bool, error) {
	return s.store.Find(ctx, sessionID, tool, fp, subject)
}

type erasureCountingLog struct {
	*stores.MemorySessionLog
	loads int
}

func (s *erasureCountingLog) Load(ctx context.Context, sessionID string) (stores.History, error) {
	s.loads++
	return s.MemorySessionLog.Load(ctx, sessionID)
}

type erasureCountingMaps struct {
	*stores.MemoryRedactionMaps
	gets    int
	deletes int
}

func (s *erasureCountingMaps) Get(ctx context.Context, tenant, session string) (types.RedactionMap, error) {
	s.gets++
	return s.MemoryRedactionMaps.Get(ctx, tenant, session)
}

func (s *erasureCountingMaps) Delete(ctx context.Context, tenant, session string) error {
	s.deletes++
	return s.MemoryRedactionMaps.Delete(ctx, tenant, session)
}

// Store wrappers below keep only the base port surface, so the erasure
// preflight sees a store without its optional eraser interface.
type sessionLogWithoutEraser struct{ stores.SessionLog }
type runsWithoutEraser struct{ stores.Runs }
type eventLogWithoutEraser struct{ stores.EventLog }
type checkpointsWithoutEraser struct{ stores.Checkpoints }
type outputsWithoutEraser struct{ stores.OutputStore }
type notesWithoutEraser struct{ stores.NotesStore }
type redactionMapsWithoutEraser struct{ stores.RedactionMaps }

// legacyErasureLog exposes only the unfenced SessionEraser and
// ErasureCompleter ports, so EraseSubject takes the serialized legacy path.
type legacyErasureLog struct {
	stores.SessionLog
	stores.SessionEraser
	stores.ErasureCompleter
}

func TestEraseSubjectLegacyFallback(t *testing.T) {
	f := newEraseStores()
	ctx := eraseCtx("t1", "u1")
	f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser})
	f.stack.stores.SessionLog = legacyErasureLog{
		SessionLog:       f.sessions,
		SessionEraser:    f.sessions,
		ErasureCompleter: f.sessions,
	}
	report, err := f.stack.EraseSubject(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("legacy erase: %v", err)
	}
	if report.Sessions != 1 {
		t.Fatalf("report.Sessions = %d, want 1", report.Sessions)
	}
	if _, err := f.sessions.Load(ctx, "s1"); !errors.Is(err, stores.ErrSessionNotFound) {
		t.Fatalf("session survived legacy erasure: %v", err)
	}
	second, err := f.stack.EraseSubject(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("second legacy erase: %v", err)
	}
	if second.Sessions != 0 {
		t.Fatalf("second report.Sessions = %d, want 0 after completion", second.Sessions)
	}
}

type eraseSubjectOutcome struct {
	report EraseReport
	err    error
}

func waitEraseSubjectOutcome(t *testing.T, ch <-chan eraseSubjectOutcome, label string) eraseSubjectOutcome {
	t.Helper()
	select {
	case out := <-ch:
		return out
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
		return eraseSubjectOutcome{}
	}
}

func waitErasureSignal(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

// blockingLegacyErasureLog exposes only the unfenced SessionEraser and
// ErasureCompleter ports and holds every completion until release closes.
type blockingLegacyErasureLog struct {
	stores.SessionLog
	inner     *stores.MemorySessionLog
	erases    chan string
	completes chan string
	release   chan struct{}
}

func (s *blockingLegacyErasureLog) EraseSessions(ctx context.Context, tenant, subject string) (stores.ErasedSessions, error) {
	s.erases <- subject
	return s.inner.EraseSessions(ctx, tenant, subject)
}

func (s *blockingLegacyErasureLog) CompleteErasure(ctx context.Context, tenant, subject string, sessionIDs []string) error {
	s.completes <- subject
	<-s.release
	return s.inner.CompleteErasure(ctx, tenant, subject, sessionIDs)
}

func TestEraseSubjectLegacySerialization(t *testing.T) {
	f := newEraseStores()
	ctxOne := eraseCtx("t1", "u1")
	ctxTwo := eraseCtx("t1", "u2")
	f.seedSession(t, ctxOne, "s1", types.Message{Role: types.RoleUser})
	f.seedSession(t, ctxTwo, "s2", types.Message{Role: types.RoleUser})
	log := &blockingLegacyErasureLog{
		SessionLog: f.sessions,
		inner:      f.sessions,
		erases:     make(chan string, 2),
		completes:  make(chan string, 2),
		release:    make(chan struct{}),
	}
	f.stack.stores.SessionLog = log
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(log.release) }) }
	defer release()

	waitEvent := func(ch chan string, want, label string) {
		t.Helper()
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("%s = %q, want %q", label, got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for %s", label)
		}
	}

	firstDone := make(chan eraseSubjectOutcome, 1)
	go func() {
		report, err := f.stack.EraseSubject(ctxOne, "t1", "u1")
		firstDone <- eraseSubjectOutcome{report: report, err: err}
	}()
	waitEvent(log.erases, "u1", "first erasure")
	waitEvent(log.completes, "u1", "first completion")

	secondStarted := make(chan struct{})
	secondDone := make(chan eraseSubjectOutcome, 1)
	go func() {
		close(secondStarted)
		report, err := f.stack.EraseSubject(ctxTwo, "t1", "u2")
		secondDone <- eraseSubjectOutcome{report: report, err: err}
	}()
	select {
	case <-secondStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for the second erasure to start")
	}
	select {
	case got := <-log.erases:
		release()
		t.Fatalf("second erasure started %q while the first completion was blocked", got)
	case <-time.After(100 * time.Millisecond):
	}

	release()
	first := waitEraseSubjectOutcome(t, firstDone, "first erase")
	if first.err != nil || first.report.Sessions != 1 {
		t.Fatalf("first = %+v, err = %v, want one erased session", first.report, first.err)
	}
	second := waitEraseSubjectOutcome(t, secondDone, "second erase")
	if second.err != nil || second.report.Sessions != 1 {
		t.Fatalf("second = %+v, err = %v, want one erased session", second.report, second.err)
	}
	waitEvent(log.erases, "u2", "second erasure")
	waitEvent(log.completes, "u2", "second completion")
	select {
	case got := <-log.erases:
		t.Fatalf("unexpected extra erasure %q", got)
	default:
	}
	select {
	case got := <-log.completes:
		t.Fatalf("unexpected extra completion %q", got)
	default:
	}
	for _, tc := range []struct {
		ctx context.Context
		id  string
	}{{ctxOne, "s1"}, {ctxTwo, "s2"}} {
		if _, err := f.sessions.Load(tc.ctx, tc.id); !errors.Is(err, stores.ErrSessionNotFound) {
			t.Fatalf("session %s survived: %v", tc.id, err)
		}
	}
}

// interleavingFencedLog exposes the generation-fenced ports and holds the
// first two completions, so a test can interleave Stack.EraseSubject calls
// between session erasure and completion.
type interleavingFencedLog struct {
	stores.SessionLog
	inner *stores.MemorySessionLog

	mu            sync.Mutex
	completions   int
	firstEnter    chan struct{}
	releaseFirst  chan struct{}
	secondEnter   chan struct{}
	releaseSecond chan struct{}
}

func newInterleavingFencedLog(inner *stores.MemorySessionLog) *interleavingFencedLog {
	return &interleavingFencedLog{
		SessionLog:    inner,
		inner:         inner,
		firstEnter:    make(chan struct{}),
		releaseFirst:  make(chan struct{}),
		secondEnter:   make(chan struct{}),
		releaseSecond: make(chan struct{}),
	}
}

func (s *interleavingFencedLog) EraseSessions(ctx context.Context, tenant, subject string) (stores.ErasedSessions, error) {
	return s.inner.EraseSessions(ctx, tenant, subject)
}

func (s *interleavingFencedLog) EraseSessionsWithGeneration(ctx context.Context, tenant, subject string) (stores.ErasedSessions, stores.ErasureGeneration, error) {
	return s.inner.EraseSessionsWithGeneration(ctx, tenant, subject)
}

func (s *interleavingFencedLog) CompleteErasureIf(ctx context.Context, tenant, subject string, generation stores.ErasureGeneration, sessionIDs []string) error {
	s.mu.Lock()
	s.completions++
	n := s.completions
	s.mu.Unlock()
	switch n {
	case 1:
		close(s.firstEnter)
		<-s.releaseFirst
	case 2:
		close(s.secondEnter)
		<-s.releaseSecond
	}
	return s.inner.CompleteErasureIf(ctx, tenant, subject, generation, sessionIDs)
}

func TestEraseSubjectGenerationInterleaving(t *testing.T) {
	f := newEraseStores()
	ctx := eraseCtx("t1", "u1")
	seedImage := func(ref string) {
		t.Helper()
		f.seedSession(t, ctx, "s1", types.Message{Role: types.RoleUser, Blocks: []types.Block{
			types.Image{Blob: types.Blob{Ref: ref}},
		}})
	}
	seedImage("b1")
	log := newInterleavingFencedLog(f.sessions)
	f.stack.stores.SessionLog = log
	var firstOnce, secondOnce sync.Once
	releaseFirst := func() { firstOnce.Do(func() { close(log.releaseFirst) }) }
	releaseSecond := func() { secondOnce.Do(func() { close(log.releaseSecond) }) }
	defer releaseFirst()
	defer releaseSecond()

	firstDone := make(chan eraseSubjectOutcome, 1)
	go func() {
		report, err := f.stack.EraseSubject(ctx, "t1", "u1")
		firstDone <- eraseSubjectOutcome{report: report, err: err}
	}()
	waitErasureSignal(t, log.firstEnter, "first completion")
	seedImage("b2")

	secondDone := make(chan eraseSubjectOutcome, 1)
	go func() {
		report, err := f.stack.EraseSubject(ctx, "t1", "u1")
		secondDone <- eraseSubjectOutcome{report: report, err: err}
	}()
	waitErasureSignal(t, log.secondEnter, "second completion")

	releaseFirst()
	first := waitEraseSubjectOutcome(t, firstDone, "first erase")
	if first.err != nil || first.report.Sessions != 1 {
		t.Fatalf("first = %+v, err = %v, want one erased session", first.report, first.err)
	}

	// The first call's stale completion ran while the second call's
	// generation still owned the pending record, so a third call must
	// still observe the recreated session and both generations' refs.
	third, err := f.stack.EraseSubject(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("third erase: %v", err)
	}
	if third.Sessions != 1 || !slices.Equal(third.BlobRefs, []string{"b1", "b2"}) {
		t.Fatalf("third = %+v, want the pending record with refs [b1 b2]", third)
	}

	releaseSecond()
	second := waitEraseSubjectOutcome(t, secondDone, "second erase")
	if second.err != nil || second.report.Sessions != 1 {
		t.Fatalf("second = %+v, err = %v, want one erased session", second.report, second.err)
	}

	fourth, err := f.stack.EraseSubject(ctx, "t1", "u1")
	if err != nil {
		t.Fatalf("fourth erase: %v", err)
	}
	if fourth.Sessions != 0 || len(fourth.BlobRefs) != 0 {
		t.Fatalf("fourth = %+v, want a cleared erasure record", fourth)
	}
}
