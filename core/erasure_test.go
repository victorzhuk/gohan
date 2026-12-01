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
		if err == nil || err.Error() != "erase subject: grant store does not support erasure" {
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
	refs := checkpointBlobRefs(cps)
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
