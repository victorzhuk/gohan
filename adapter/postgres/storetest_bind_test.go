//go:build full

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/adapter/postgres"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/storetest"
)

var bindPrincipal = types.Principal{
	Subject: "u1",
	Tenant:  "t1",
	Scopes: []string{
		types.ScopeSessionRead,
		types.ScopeSessionWrite,
		types.ScopeSessionHold,
		types.ScopeSessionControl,
		"flow:run",
	},
}

func bindCtx(ctx context.Context) context.Context {
	if _, ok := types.PrincipalFrom(ctx); ok {
		return ctx
	}
	return types.WithPrincipal(ctx, bindPrincipal)
}

func bindSchema(name string) string {
	return fmt.Sprintf("bind_%s_%d", name, time.Now().UnixNano())
}

func TestSessionLog(t *testing.T) {
	storetest.SessionLog(t, func(ctx context.Context) (storetest.SessionLogStore, error) {
		clk := &advClock{now: time.Now()}
		db := newDB(t, bindSchema("sessionlog"), postgres.WithClock(clk.Now))
		return sessionLogBinding{s: postgres.NewSessionLog(db), clk: clk}, nil
	})
}

type sessionLogBinding struct {
	s   *postgres.SessionLog
	clk *advClock
}

func (b sessionLogBinding) Load(ctx context.Context, sessionID string) (storetest.SessionHistory, error) {
	h, err := b.s.Load(bindCtx(ctx), sessionID)
	if err != nil {
		return storetest.SessionHistory{}, err
	}
	return storetest.SessionHistory{Messages: h.Messages, Version: h.Version}, nil
}

func (b sessionLogBinding) Append(ctx context.Context, sessionID string, expectedVersion int64, msgs ...types.Message) (int64, error) {
	return b.s.Append(bindCtx(ctx), sessionID, expectedVersion, msgs...)
}

func (b sessionLogBinding) Purge(ctx context.Context, olderThan time.Time) (int, error) {
	return b.s.Purge(ctx, olderThan)
}

func (b sessionLogBinding) Delete(ctx context.Context, sessionID string) error {
	return b.s.Delete(bindCtx(ctx), sessionID)
}

func (b sessionLogBinding) SetGeneratedTitle(ctx context.Context, sessionID, title string) (bool, error) {
	return b.s.SetGeneratedTitle(ctx, sessionID, title)
}

func (b sessionLogBinding) Sessions(ctx context.Context, owner types.SessionOwner, q stores.SessionQuery) ([]stores.SessionMeta, string, error) {
	return b.s.Sessions(ctx, owner, q)
}

func (b sessionLogBinding) UpdateSession(ctx context.Context, sessionID string, p stores.SessionPatch) error {
	return b.s.UpdateSession(ctx, sessionID, p)
}

func (b sessionLogBinding) Control(ctx context.Context, sessionID string) (stores.SessionControl, error) {
	return b.s.Control(ctx, sessionID)
}

func (b sessionLogBinding) SetControl(ctx context.Context, sessionID string, control stores.SessionControl) error {
	return b.s.SetControl(ctx, sessionID, control)
}

func (b sessionLogBinding) Now() time.Time {
	return b.clk.Now()
}

func (b sessionLogBinding) Advance(d time.Duration) {
	b.clk.Advance(d)
}

func checkpointToStore(cp storetest.Checkpoint) stores.Checkpoint {
	return stores.Checkpoint{
		RunID:          cp.RunID,
		SessionID:      cp.SessionID,
		Flow:           cp.Flow,
		Backend:        cp.Backend,
		BackendVersion: cp.BackendVersion,
		Reason:         cp.Reason,
		Originator:     cp.Originator,
		Data:           cp.Data,
		Child:          cp.Child,
		Workspace:      stores.WorkspaceRef(cp.Workspace),
		ExpiresAt:      cp.ExpiresAt,
		Token:          cp.Token,
	}
}

func checkpointFromStore(cp stores.Checkpoint) storetest.Checkpoint {
	return storetest.Checkpoint{
		RunID:          cp.RunID,
		SessionID:      cp.SessionID,
		Flow:           cp.Flow,
		Backend:        cp.Backend,
		BackendVersion: cp.BackendVersion,
		Reason:         cp.Reason,
		Originator:     cp.Originator,
		Data:           cp.Data,
		Child:          cp.Child,
		Workspace:      string(cp.Workspace),
		ExpiresAt:      cp.ExpiresAt,
		Token:          cp.Token,
	}
}

func inputToStore(in storetest.ResumeInput) stores.ResumeInput {
	return stores.ResumeInput{Approver: in.Approver, Verdict: stores.ApprovalVerdict(in.Verdict), Args: in.Args, Data: in.Data, Reason: in.Reason}
}

func inputFromStore(in stores.ResumeInput) storetest.ResumeInput {
	return storetest.ResumeInput{Approver: in.Approver, Verdict: storetest.ApprovalVerdict(in.Verdict), Args: in.Args, Data: in.Data, Reason: in.Reason}
}

type checkpointsBinding struct {
	s     *postgres.Checkpoints
	runID string
}

func (b checkpointsBinding) Put(ctx context.Context, cp storetest.Checkpoint) (types.ResumeToken, error) {
	in := checkpointToStore(cp)
	in.RunID = b.runID
	return b.s.Put(ctx, in)
}

func (b checkpointsBinding) Consume(ctx context.Context, t types.ResumeToken, in storetest.ResumeInput) (storetest.Checkpoint, error) {
	cp, err := b.s.Consume(ctx, t, inputToStore(in))
	if err != nil {
		return storetest.Checkpoint{}, err
	}
	cp.RunID = ""
	return checkpointFromStore(cp), nil
}

func (b checkpointsBinding) PendingInput(ctx context.Context, runID string) (storetest.Checkpoint, storetest.ResumeInput, error) {
	cp, in, err := b.s.PendingInput(ctx, runID)
	if err != nil {
		return storetest.Checkpoint{}, storetest.ResumeInput{}, err
	}
	cp.RunID = ""
	out := inputFromStore(in)
	return checkpointFromStore(cp), out, nil
}

func (b checkpointsBinding) Peek(ctx context.Context, t types.ResumeToken) (storetest.Checkpoint, error) {
	cp, err := b.s.Peek(ctx, t)
	if err != nil {
		return storetest.Checkpoint{}, err
	}
	cp.RunID = ""
	return checkpointFromStore(cp), nil
}

func (b checkpointsBinding) ConsumeIf(ctx context.Context, t types.ResumeToken, expected storetest.Checkpoint, in storetest.ResumeInput) (storetest.Checkpoint, error) {
	exp := checkpointToStore(expected)
	exp.RunID = b.runID
	cp, err := b.s.ConsumeIf(ctx, t, exp, inputToStore(in))
	if err != nil {
		return storetest.Checkpoint{}, err
	}
	cp.RunID = ""
	return checkpointFromStore(cp), nil
}

func (b checkpointsBinding) UpdatePending(ctx context.Context, t types.ResumeToken, expected, next storetest.Checkpoint) error {
	exp, nxt := checkpointToStore(expected), checkpointToStore(next)
	exp.RunID, nxt.RunID = b.runID, b.runID
	return b.s.UpdatePending(ctx, t, exp, nxt)
}

func newCheckpoints(t *testing.T, runID string) checkpointsBinding {
	t.Helper()
	db := newDB(t, bindSchema("checkpoints"))
	s := postgres.NewCheckpoints(db, postgres.WithCheckpointRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
		return types.RunInfo{RunID: runID}, true
	}))
	return checkpointsBinding{s: s, runID: runID}
}

func TestCheckpoints(t *testing.T) {
	storetest.Checkpoints(t, func(ctx context.Context, runID string) (storetest.CheckpointStore, error) {
		return newCheckpoints(t, runID), nil
	})
	storetest.CheckpointsResumer(t, func(ctx context.Context, runID string) (storetest.CheckpointResumerStore, error) {
		return newCheckpoints(t, runID), nil
	})
}

type advClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *advClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func (c *advClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func stateToStore(s storetest.RunState) stores.RunState { return stores.RunState(s) }
func stateFromStore(s stores.RunState) storetest.RunState {
	return storetest.RunState(s)
}

type runsBinding struct {
	s *postgres.Runs
}

func rowToStore(r storetest.RunRow) stores.Run {
	return stores.Run{SessionID: r.SessionID, RunID: r.RunID, OperationID: r.OperationID, State: stateToStore(r.State), Heartbeat: r.Heartbeat}
}

func runFromStore(r stores.Run) storetest.RunRow {
	return storetest.RunRow{
		SessionID: r.SessionID, RunID: r.RunID, OperationID: r.OperationID,
		State: stateFromStore(r.State), Heartbeat: r.Heartbeat,
		Uncertain: r.Uncertain, ResultRef: r.ResultRef,
	}
}

func (b runsBinding) Start(ctx context.Context, r storetest.RunRow, ttl time.Duration) (storetest.Lease, error) {
	l, err := b.s.Start(ctx, rowToStore(r), ttl)
	return storetest.Lease{RunID: l.RunID, Generation: l.Generation}, err
}

func (b runsBinding) Heartbeat(ctx context.Context, l storetest.Lease) (storetest.Lease, error) {
	got, err := b.s.Heartbeat(ctx, stores.Lease{RunID: l.RunID, Generation: l.Generation})
	return storetest.Lease{RunID: got.RunID, Generation: got.Generation}, err
}

func (b runsBinding) Suspend(ctx context.Context, l storetest.Lease, token types.ResumeToken) error {
	return b.s.Suspend(ctx, stores.Lease{RunID: l.RunID, Generation: l.Generation}, token)
}

func (b runsBinding) Resuming(ctx context.Context, runID string, ttl time.Duration) (storetest.Lease, error) {
	l, err := b.s.Resuming(ctx, runID, ttl)
	return storetest.Lease{RunID: l.RunID, Generation: l.Generation}, err
}

func (b runsBinding) Finish(ctx context.Context, l storetest.Lease, state storetest.RunState, uncertain []types.CallKey, resultRef string) error {
	return b.s.Finish(ctx, stores.Lease{RunID: l.RunID, Generation: l.Generation}, stateToStore(state), uncertain, resultRef)
}

func (b runsBinding) FinishWithReason(ctx context.Context, l storetest.Lease, state storetest.RunState, uncertain []types.CallKey, resultRef string, reason types.StopReason) error {
	return b.s.FinishWithReason(ctx, stores.Lease{RunID: l.RunID, Generation: l.Generation}, stateToStore(state), uncertain, resultRef, reason)
}

func (b runsBinding) ByOperation(ctx context.Context, tenant, operationID string) (storetest.RunRow, error) {
	r, err := b.s.ByOperation(ctx, tenant, operationID)
	return runFromStore(r), err
}

func (b runsBinding) Stale(ctx context.Context, staleAfter time.Duration, limit int) ([]storetest.RunRow, error) {
	rs, err := b.s.Stale(ctx, staleAfter, limit)
	if err != nil {
		return nil, err
	}
	out := make([]storetest.RunRow, len(rs))
	for i, r := range rs {
		out[i] = runFromStore(r)
	}
	return out, nil
}

func (b runsBinding) Reclaim(ctx context.Context, r storetest.RunRow, ttl time.Duration) (storetest.Lease, error) {
	l, err := b.s.Reclaim(ctx, stores.Run{RunID: r.RunID, SessionID: r.SessionID}, ttl)
	return storetest.Lease{RunID: l.RunID, Generation: l.Generation}, err
}

func (b runsBinding) Signal(ctx context.Context, runID string, s storetest.Signal) error {
	return b.s.Signal(ctx, runID, stores.Signal{Kind: stores.SignalKind(s.Kind), Message: s.Message})
}

func (b runsBinding) Drain(ctx context.Context, l storetest.Lease) ([]storetest.Signal, error) {
	sigs, err := b.s.Drain(ctx, stores.Lease{RunID: l.RunID, Generation: l.Generation})
	if err != nil {
		return nil, err
	}
	out := make([]storetest.Signal, len(sigs))
	for i, sig := range sigs {
		out[i] = storetest.Signal{Kind: storetest.SignalKind(sig.Kind), Message: sig.Message}
	}
	return out, nil
}

func (b runsBinding) Notices(ctx context.Context, limit int) ([]types.RunNotice, error) {
	return b.s.Notices(ctx, limit)
}

func (b runsBinding) AckNotice(ctx context.Context, id string) error {
	return b.s.AckNotice(ctx, id)
}

func (b runsBinding) SuspendWithReason(ctx context.Context, l storetest.Lease, t types.ResumeToken, reason types.SuspendReason) error {
	return b.s.SuspendWithReason(ctx, stores.Lease{RunID: l.RunID, Generation: l.Generation}, t, reason)
}

func (b runsBinding) Preempted(ctx context.Context, limit int) ([]storetest.RunRow, error) {
	runs, err := b.s.Preempted(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]storetest.RunRow, len(runs))
	for i, r := range runs {
		out[i] = runFromStore(r)
	}
	return out, nil
}

// newRunsDB bounds each per-iteration pool so a test that opens many stores
// in one subtest stays under the server's connection limit.
func newRunsDB(t *testing.T, schema string, opts ...postgres.Option) *postgres.DB {
	t.Helper()
	cfg, err := pgxpool.ParseConfig(dsn(t))
	if err != nil {
		t.Fatalf("parse pool config: %v", err)
	}
	cfg.MaxConns = 3
	return newDB(t, schema, append([]postgres.Option{postgres.WithPool(cfg)}, opts...)...)
}

func TestRuns(t *testing.T) {
	storetest.Runs(t, func(t *testing.T) (storetest.RunStore, storetest.RunClock) {
		t.Helper()
		clk := &advClock{now: time.Now()}
		db := newRunsDB(t, bindSchema("runs"), postgres.WithClock(clk.Now))
		return runsBinding{s: postgres.NewRuns(db)}, clk
	})
}

// checkpointRunPort mirrors the optional token-fenced resume surface by
// structure: the root stores.CheckpointRuns is not part of the published
// release this module resolves independently, so the tests assert the
// released method signatures on the concrete store directly.
type checkpointRunPort interface {
	SuspensionToken(context.Context, string) (types.ResumeToken, error)
	ResumingCheckpoint(context.Context, string, types.ResumeToken, time.Duration) (stores.Lease, error)
}

// runsFencedBinding exposes the optional token-fenced surface beside the
// frozen Runs port view.
type runsFencedBinding struct {
	runsBinding
	cp checkpointRunPort
}

func (b runsFencedBinding) SuspensionToken(ctx context.Context, runID string) (types.ResumeToken, error) {
	return b.cp.SuspensionToken(ctx, runID)
}

func (b runsFencedBinding) ResumingCheckpoint(ctx context.Context, runID string, t types.ResumeToken, ttl time.Duration) (storetest.Lease, error) {
	l, err := b.cp.ResumingCheckpoint(ctx, runID, t, ttl)
	return storetest.Lease{RunID: l.RunID, Generation: l.Generation}, err
}

func TestRunsWithCheckpoints(t *testing.T) {
	storetest.RunsWithCheckpoints(t, func(t *testing.T) (storetest.RunCheckpointStore, storetest.RunClock) {
		t.Helper()
		clk := &advClock{now: time.Now()}
		db := newDB(t, bindSchema("runs_fence"), postgres.WithClock(clk.Now))
		runs := postgres.NewRuns(db)
		return runsFencedBinding{runsBinding{s: runs}, runs}, clk
	})
}

// recoveryBinding pairs the checkpoints and runs adapters recovery
// discovery consults on one schema. Checkpoints carry their run id on the
// checkpoint itself, so discovery keys on what the suite put.
type recoveryBinding struct {
	checkpointsBinding
	runsBinding
}

func (b recoveryBinding) Put(ctx context.Context, cp storetest.Checkpoint) (types.ResumeToken, error) {
	return b.checkpointsBinding.s.Put(ctx, checkpointToStore(cp))
}

func (b recoveryBinding) ResumeReady(ctx context.Context, limit int) ([]storetest.Checkpoint, error) {
	cps, err := b.checkpointsBinding.s.ResumeReady(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]storetest.Checkpoint, len(cps))
	for i, cp := range cps {
		out[i] = checkpointFromStore(cp)
	}
	return out, nil
}

func TestRecoveryDiscovery(t *testing.T) {
	storetest.RecoveryDiscovery(t, func(t *testing.T) (storetest.RecoveryStore, error) {
		t.Helper()
		db := newDB(t, bindSchema("recovery_suite"))
		return recoveryBinding{
			checkpointsBinding{s: postgres.NewCheckpoints(db)},
			runsBinding{s: postgres.NewRuns(db)},
		}, nil
	})
}

type journalBinding struct{ s *postgres.Journal }

func journalEntryFromStore(e stores.Entry) storetest.JournalEntry {
	return storetest.JournalEntry{
		State:       storetest.JournalEntryState(e.State),
		Fingerprint: string(e.Fingerprint),
		Key:         e.Key,
		Result:      e.Result,
	}
}

func (b journalBinding) Reserve(ctx context.Context, k types.CallKey, tool string, fp string, args json.RawMessage) (storetest.JournalEntry, bool, error) {
	e, created, err := b.s.Reserve(ctx, k, tool, stores.Fingerprint(fp), args)
	if err != nil {
		return storetest.JournalEntry{}, created, err
	}
	return journalEntryFromStore(e), created, nil
}

func (b journalBinding) Complete(ctx context.Context, k types.CallKey, res types.ToolResult) error {
	return b.s.Complete(ctx, k, res)
}

func (b journalBinding) ByFingerprint(ctx context.Context, sessionID string, fp string) ([]storetest.JournalEntry, error) {
	entries, err := b.s.ByFingerprint(ctx, sessionID, stores.Fingerprint(fp))
	if err != nil {
		return nil, err
	}
	out := make([]storetest.JournalEntry, len(entries))
	for i, e := range entries {
		out[i] = journalEntryFromStore(e)
	}
	return out, nil
}

func (b journalBinding) Unknown(ctx context.Context, sessionID string) ([]storetest.JournalEntry, error) {
	entries, err := b.s.Unknown(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]storetest.JournalEntry, len(entries))
	for i, e := range entries {
		out[i] = journalEntryFromStore(e)
	}
	return out, nil
}

func TestJournal(t *testing.T) {
	storetest.Journal(t, func(t *testing.T, replayTTL time.Duration) storetest.JournalStore {
		t.Helper()
		db := newDB(t, bindSchema("journal"))
		return journalBinding{s: postgres.NewJournal(db, postgres.WithJournalTTL(replayTTL))}
	})
}

type auditBinding struct{ s stores.AuditLog }

func (b auditBinding) Append(ctx context.Context, r storetest.AuditRecord) error {
	return b.s.Append(ctx, auditToStore(r))
}

func (b auditBinding) Read(ctx context.Context, sessionID string) iter.Seq2[storetest.AuditRecord, error] {
	return func(yield func(storetest.AuditRecord, error) bool) {
		for rec, err := range b.s.Read(ctx, sessionID) {
			if err != nil {
				yield(storetest.AuditRecord{}, err)
				return
			}
			if !yield(auditFromStore(rec), nil) {
				return
			}
		}
	}
}

func (b auditBinding) Purge(ctx context.Context, tenant string, olderThan time.Time) (int, error) {
	return b.s.Purge(ctx, tenant, olderThan)
}

func auditToStore(r storetest.AuditRecord) stores.AuditRecord {
	return stores.AuditRecord{
		Kind:          stores.AuditKind(r.Kind),
		At:            r.At,
		SessionID:     r.SessionID,
		RunID:         r.RunID,
		RootRunID:     r.RootRunID,
		Flow:          r.Flow,
		ReleaseID:     r.ReleaseID,
		Variant:       r.Variant,
		PromptName:    r.PromptName,
		PromptVersion: r.PromptVersion,
		Subject:       r.Subject,
		Tenant:        r.Tenant,
		Tool:          r.Tool,
		Effect:        r.Effect,
		ArgsChecksum:  r.ArgsChecksum,
		Decision:      r.Decision,
		Confidence:    r.Confidence,
		Approver:      r.Approver,
		Verdict:       r.Verdict,
		Outcome:       r.Outcome,
		ResultSHA:     r.ResultSHA,
		ResultBytes:   r.ResultBytes,
		Stage:         r.Stage,
		Model:         r.Model,
		ModelVersion:  r.ModelVersion,
		ManifestHash:  r.ManifestHash,
		PrevHash:      r.PrevHash,
		Hash:          r.Hash,
	}
}

func auditFromStore(r stores.AuditRecord) storetest.AuditRecord {
	return storetest.AuditRecord{
		Kind:          storetest.AuditKind(r.Kind),
		At:            r.At,
		SessionID:     r.SessionID,
		RunID:         r.RunID,
		RootRunID:     r.RootRunID,
		Flow:          r.Flow,
		ReleaseID:     r.ReleaseID,
		Variant:       r.Variant,
		PromptName:    r.PromptName,
		PromptVersion: r.PromptVersion,
		Subject:       r.Subject,
		Tenant:        r.Tenant,
		Tool:          r.Tool,
		Effect:        r.Effect,
		ArgsChecksum:  r.ArgsChecksum,
		Decision:      r.Decision,
		Confidence:    r.Confidence,
		Approver:      r.Approver,
		Verdict:       r.Verdict,
		Outcome:       r.Outcome,
		ResultSHA:     r.ResultSHA,
		ResultBytes:   r.ResultBytes,
		Stage:         r.Stage,
		Model:         r.Model,
		ModelVersion:  r.ModelVersion,
		ManifestHash:  r.ManifestHash,
		PrevHash:      r.PrevHash,
		Hash:          r.Hash,
	}
}

func TestAuditLog(t *testing.T) {
	storetest.AuditLog(t, func(t *testing.T) storetest.AuditStore {
		t.Helper()
		db := newDB(t, bindSchema("audit"))
		return auditBinding{s: postgres.NewAuditLog(db)}
	})
}

type eventLogBinding struct{ s *postgres.EventLog }

func (b eventLogBinding) Append(ctx context.Context, runID string, e storetest.Event) error {
	return b.s.Append(ctx, runID, stores.Event(e))
}

func (b eventLogBinding) Read(ctx context.Context, runID string, afterSeq int64) iter.Seq2[storetest.Event, error] {
	return func(yield func(storetest.Event, error) bool) {
		for e, err := range b.s.Read(ctx, runID, afterSeq) {
			if err != nil {
				yield(storetest.Event{}, err)
				return
			}
			if !yield(storetest.Event(e), nil) {
				return
			}
		}
	}
}

func (b eventLogBinding) Expire(ctx context.Context, olderThan time.Time) error {
	return b.s.Expire(ctx, olderThan)
}

func (b eventLogBinding) EraseRuns(ctx context.Context, runIDs []string) (int, error) {
	return b.s.EraseRuns(ctx, runIDs)
}

func (b eventLogBinding) ExpireRuns(ctx context.Context, runIDs []string, olderThan time.Time) (int, error) {
	return b.s.ExpireRuns(ctx, runIDs, olderThan)
}

func TestEventLog(t *testing.T) {
	storetest.EventLog(t, func(t *testing.T, now func() time.Time, capacity int) storetest.EventLogStore {
		t.Helper()
		db := newDB(t, bindSchema("events"), postgres.WithClock(now))
		if _, err := postgres.Maintain(context.Background(), db.Pool(), postgres.MaintainOptions{Schema: db.Schema(), WindowDays: 2, Now: now}); err != nil {
			t.Fatalf("Maintain: %v", err)
		}
		return eventLogBinding{s: postgres.NewEventLog(db, postgres.WithEventLogCapacity(capacity))}
	})
}

var outputsPrincipal = types.Principal{
	Tenant:  "t-a",
	Subject: "u1",
	Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, types.ScopeSessionHold},
}

type outputsBinding struct{ s *postgres.Outputs }

func (b outputsBinding) Put(ctx context.Context, ri types.RunInfo, content []types.Block) (string, error) {
	return b.s.Put(ctx, ri, content)
}

func (b outputsBinding) Get(ctx context.Context, ref string) ([]byte, error) {
	return b.s.Get(ctx, ref)
}

func (b outputsBinding) DeleteSessionDependents(ctx context.Context, sessionID string) error {
	return b.s.DeleteSessionDependents(ctx, sessionID)
}

func (b outputsBinding) EraseSubject(ctx context.Context, tenant, subject string) (int, error) {
	return b.s.EraseSubject(ctx, tenant, subject)
}

func newOutputsHarness(t *testing.T) (outputsBinding, func(sessionID string, held bool)) {
	t.Helper()
	db := newDB(t, bindSchema("outputs"))
	outs := postgres.NewOutputs(db)
	sessions := postgres.NewSessionLog(db)
	setHeld := func(sessionID string, held bool) {
		t.Helper()
		ctx := types.WithPrincipal(context.Background(), outputsPrincipal)
		if _, err := sessions.Load(ctx, sessionID); errors.Is(err, stores.ErrSessionNotFound) {
			if _, err := sessions.Append(ctx, sessionID, 0, types.Message{
				Blocks: []types.Block{types.Text{Text: "hi"}},
			}); err != nil {
				t.Fatalf("seed session %s: %v", sessionID, err)
			}
		} else if err != nil {
			t.Fatalf("load session %s: %v", sessionID, err)
		}
		hold := ""
		if held {
			hold = "case-1"
		}
		if err := sessions.UpdateSession(ctx, sessionID, stores.SessionPatch{Hold: &hold}); err != nil {
			t.Fatalf("set hold %s=%v: %v", sessionID, held, err)
		}
	}
	return outputsBinding{s: outs}, setHeld
}

func TestOutputs(t *testing.T) {
	storetest.Outputs(t, func(t *testing.T) (storetest.OutputsStore, func(string, bool)) {
		return newOutputsHarness(t)
	})
}

// TestOutputsSubjectErasureHeld drives last-claim subject erasure against
// held sessions: a hold keeps the sole claim and its bytes, and releasing
// the hold lets the erasure drop the ref.
func TestOutputsSubjectErasureHeld(t *testing.T) {
	ctx := context.Background()
	outs, setHeld := newOutputsHarness(t)
	ri := func(sessionID string) types.RunInfo {
		return types.RunInfo{SessionID: sessionID, Principal: outputsPrincipal}
	}
	ref, err := outs.Put(ctx, ri("s-held"), []types.Block{types.Text{Text: "held-bytes"}})
	if err != nil {
		t.Fatalf("Put s-held: %v", err)
	}
	if _, err := outs.Put(ctx, ri("s-free"), []types.Block{types.Text{Text: "held-bytes"}}); err != nil {
		t.Fatalf("Put s-free: %v", err)
	}
	setHeld("s-held", true)
	removed, err := outs.EraseSubject(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("EraseSubject with held session: %v", err)
	}
	if removed != 0 {
		t.Fatalf("EraseSubject removed %d refs while a held claim remains, want 0", removed)
	}
	kept, err := outs.Get(ctx, ref)
	if err != nil {
		t.Fatalf("held claim lost its bytes: %v", err)
	}
	if len(kept) == 0 {
		t.Fatal("held ref returned empty bytes")
	}
	setHeld("s-held", false)
	removed, err = outs.EraseSubject(ctx, "t-a", "u1")
	if err != nil {
		t.Fatalf("EraseSubject after hold release: %v", err)
	}
	if removed != 1 {
		t.Fatalf("EraseSubject after hold release removed %d refs, want 1", removed)
	}
	if _, err := outs.Get(ctx, ref); !errors.Is(err, stores.ErrOutputNotFound) {
		t.Fatalf("Get after last claim erased: err=%v, want ErrOutputNotFound", err)
	}
}

// TestOutputsForkCascade pins the shared-ref claim cascade across a fork: a
// fork copies the parent's claim, deleting the parent leaves the bytes live,
// and deleting the fork drops the last claim.
func TestOutputsForkCascade(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, bindSchema("outfork"))
	outputs := postgres.NewOutputs(db)
	sessions := postgres.NewSessionLog(db,
		postgres.WithSessionPrincipals(fixedPrincipal(bindPrincipal)),
		postgres.WithSessionDependents(outputs),
	)
	parent := "of-parent"
	fork := "of-fork"
	if _, err := sessions.Append(ctx, parent, 0, types.Message{Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append parent: %v", err)
	}
	if _, err := sessions.Append(ctx, fork, 0, types.Message{Blocks: []types.Block{types.Text{Text: "hi"}}}); err != nil {
		t.Fatalf("append fork: %v", err)
	}
	ri := types.RunInfo{SessionID: parent, Principal: bindPrincipal}
	ref, err := outputs.Put(ctx, ri, []types.Block{types.Text{Text: "fork-bytes"}})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := outputs.CopySessionDependents(ctx, parent, fork); err != nil {
		t.Fatalf("CopySessionDependents: %v", err)
	}
	if n := count(t, db, `SELECT count(*) FROM output_claim WHERE ref = $1`, ref); n != 2 {
		t.Fatalf("claims after fork copy = %d, want 2", n)
	}
	if err := sessions.Delete(ctx, parent); err != nil {
		t.Fatalf("Delete parent: %v", err)
	}
	got, err := outputs.Get(ctx, ref)
	if err != nil {
		t.Fatalf("Get after parent delete: %v", err)
	}
	if len(got) == 0 {
		t.Fatal("Get returned empty bytes after parent delete")
	}
	if err := sessions.Delete(ctx, fork); err != nil {
		t.Fatalf("Delete fork: %v", err)
	}
	if _, err := outputs.Get(ctx, ref); !errors.Is(err, stores.ErrOutputNotFound) {
		t.Fatalf("Get after last claim deleted: err=%v, want ErrOutputNotFound", err)
	}
}

func TestNotes(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, bindSchema("notes"))
	s := postgres.NewNotes(db)
	key := stores.NotesKey{Scope: stores.ScopeSubject, Tenant: "t1", Subject: "u1"}

	notes, version, err := s.Read(ctx, key)
	if err != nil || notes != "" || version != 0 {
		t.Fatalf("initial Read = (%q, %d, %v), want empty at version 0", notes, version, err)
	}
	v, err := s.Write(ctx, key, 0, "first")
	if err != nil || v != 1 {
		t.Fatalf("create Write = (%d, %v), want version 1", v, err)
	}
	if _, err := s.Write(ctx, key, 0, "second"); !errors.Is(err, types.ErrVersionConflict) {
		t.Fatalf("stale create Write err=%v, want ErrVersionConflict", err)
	}
	v, err = s.Write(ctx, key, 1, "second")
	if err != nil || v != 2 {
		t.Fatalf("cas Write = (%d, %v), want version 2", v, err)
	}
	notes, version, err = s.Read(ctx, key)
	if err != nil || notes != "second" || version != 2 {
		t.Fatalf("Read after writes = (%q, %d, %v)", notes, version, err)
	}
	sessionKey := stores.NotesKey{Scope: stores.ScopeSession, Tenant: "t1", Subject: "u1", Session: "s1"}
	if v, err := s.Write(ctx, sessionKey, 0, "session"); err != nil || v != 1 {
		t.Fatalf("session-scope Write = (%d, %v)", v, err)
	}
}

func TestRedaction(t *testing.T) {
	ctx := context.Background()
	db := newDB(t, bindSchema("redaction"))
	s := postgres.NewRedactionMaps(db, postgres.WithRedactionRegion("eu"))
	if s.Region() != "eu" {
		t.Fatalf("Region = %q, want eu", s.Region())
	}
	m := types.RedactionMap{Entries: map[string]types.Entity{"tok": {Kind: "email"}}}
	if _, ok := m.Entries["tok"]; !ok {
		t.Fatal("fixture lost its entry")
	}
	if err := s.Put(ctx, "t1", "s1", m); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Put(ctx, "", "", m); err == nil {
		t.Fatal("Put without tenant: err=nil, want a refusal")
	}
	got, err := s.Get(ctx, "t1", "s1")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Tenant != "t1" || got.Session != "s1" || len(got.Entries) != 1 {
		t.Fatalf("Get = %+v, want the stored map with identity filled in", got)
	}
	if _, err := s.Get(ctx, "t1", "missing"); !errors.Is(err, stores.ErrRedactionMapNotFound) {
		t.Fatalf("Get of an unknown session err=%v, want ErrRedactionMapNotFound", err)
	}
}
