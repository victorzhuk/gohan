package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// taskCloseBudget bounds the durable writes that close a task row out
// after its execution function returned.
const taskCloseBudget = 10 * time.Second

// taskLauncherImpl backs durable task rows on the run and event stores.
// One instance per handler; no process-global state.
type taskOwner struct {
	subject string
	tenant  string
}

type taskLauncherImpl struct {
	runs   stores.Runs
	events stores.EventLog

	mu        sync.Mutex
	leases    map[string]stores.Lease
	owners    map[string]taskOwner
	cancels   map[string]context.CancelFunc
	cancelled map[string]bool
}

func newTaskLauncher(runs stores.Runs, events stores.EventLog) *taskLauncherImpl {
	return &taskLauncherImpl{
		runs:      runs,
		events:    events,
		leases:    make(map[string]stores.Lease),
		owners:    make(map[string]taskOwner),
		cancels:   make(map[string]context.CancelFunc),
		cancelled: make(map[string]bool),
	}
}

func taskPrincipal(ctx context.Context) types.Principal {
	if p, ok := types.PrincipalFrom(ctx); ok {
		return p
	}
	if ri, ok := types.RunInfoFrom(ctx); ok {
		return ri.Principal
	}
	return types.Principal{}
}

func taskStartContext(ctx context.Context) context.Context {
	p := taskPrincipal(ctx)
	if p.Subject == "" && p.Tenant == "" {
		return ctx
	}
	if ri, ok := types.RunInfoFrom(ctx); ok {
		if ri.Principal.Subject == "" && ri.Principal.Tenant == "" {
			ri.Principal = p
			return types.WithRunInfo(ctx, ri)
		}
		return ctx
	}
	return types.WithRunInfo(ctx, types.RunInfo{Principal: p})
}

func (l *taskLauncherImpl) recordOwner(runID string, ctx context.Context) {
	p := taskPrincipal(ctx)
	l.mu.Lock()
	l.owners[runID] = taskOwner{subject: p.Subject, tenant: p.Tenant}
	l.mu.Unlock()
}

func (l *taskLauncherImpl) ownerTenant(runID string) string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.owners[runID].tenant
}

func newTaskID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("mcp: mint task id: %w", err)
	}
	return "mcp_" + hex.EncodeToString(b[:]), nil
}

func taskEventMeta(runID, flow string) types.EventMeta {
	return types.EventMeta{SessionID: runID, RunID: runID, RootRunID: runID, Flow: flow, Time: time.Now()}
}

func (l *taskLauncherImpl) launch(ctx context.Context, tool string, se *types.SuspendError) (TaskRef, error) {
	id, err := newTaskID()
	if err != nil {
		return TaskRef{}, err
	}
	startCtx := taskStartContext(ctx)
	lease, err := l.runs.Start(startCtx, stores.Run{
		RunID:       id,
		SessionID:   id,
		RootRunID:   id,
		OperationID: id,
		Flow:        tool,
		Backend:     "mcp",
		Mode:        types.Primary,
	}, stores.LeaseTTL)
	if err != nil {
		return TaskRef{}, fmt.Errorf("mcp: start task run: %w", err)
	}
	l.recordOwner(id, startCtx)
	if err := l.events.Append(startCtx, id, stores.Event{
		Payload: types.Suspended{Token: se.Token, Reason: se.Reason, Payload: se.Payload, WakeAt: se.WakeAt},
		Meta:    taskEventMeta(id, tool),
	}); err != nil {
		return TaskRef{}, fmt.Errorf("mcp: record task suspension: %w", err)
	}
	l.mu.Lock()
	l.leases[id] = lease
	l.mu.Unlock()
	return TaskRef{TaskID: id, RunID: id}, nil
}

// run executes fn detached from the caller's context for a Tasks-marked
// flow and closes the run row out: a new suspension keeps the row
// working, anything else records the terminal event and finishes the run.
func (l *taskLauncherImpl) run(ctx context.Context, fn func(ctx context.Context) error, runID string) {
	if fn == nil {
		return
	}
	go func() {
		runCtx, cancel := context.WithCancel(taskStartContext(context.WithoutCancel(ctx)))
		l.mu.Lock()
		l.cancels[runID] = cancel
		l.mu.Unlock()
		err := fn(runCtx)
		cancel()
		l.closeOut(err, runID, "")
	}()
}

// start mints a durable run row for a Tasks-marked tool and returns the
// execution function that closes the row out when the caller runs the
// flow detached from the request.
func (l *taskLauncherImpl) start(ctx context.Context, tool string, fn func(context.Context) error) (TaskRef, func(context.Context) error, error) {
	return l.startRun(ctx, tool, fn, nil)
}

func (l *taskLauncherImpl) startResult(ctx context.Context, tool string, fn func(context.Context) (any, error)) (TaskRef, func(context.Context) error, error) {
	var raw []byte
	var marshalErr error
	ref, exec, err := l.startRun(ctx, tool, func(ctx context.Context) error {
		out, ferr := fn(ctx)
		if ferr != nil {
			return ferr
		}
		b, merr := json.Marshal(out)
		if merr != nil {
			marshalErr = merr
			return merr
		}
		raw = b
		return nil
	}, func() (string, error) {
		return string(raw), marshalErr
	})
	return ref, exec, err
}

func (l *taskLauncherImpl) startRun(ctx context.Context, tool string, fn func(context.Context) error, resultRef func() (string, error)) (TaskRef, func(context.Context) error, error) {
	id, err := newTaskID()
	if err != nil {
		return TaskRef{}, nil, err
	}
	startCtx := taskStartContext(ctx)
	lease, err := l.runs.Start(startCtx, stores.Run{
		RunID:       id,
		SessionID:   id,
		RootRunID:   id,
		OperationID: id,
		Flow:        tool,
		Backend:     "mcp",
		Mode:        types.Primary,
	}, stores.LeaseTTL)
	if err != nil {
		return TaskRef{}, nil, fmt.Errorf("mcp: start task run: %w", err)
	}
	runCtx, cancel := context.WithCancel(taskStartContext(context.WithoutCancel(ctx)))
	l.recordOwner(id, startCtx)
	l.mu.Lock()
	l.leases[id] = lease
	l.cancels[id] = cancel
	l.mu.Unlock()
	exec := func(context.Context) error {
		err := fn(runCtx)
		cancel()
		ref := ""
		if resultRef != nil {
			ref, _ = resultRef()
		}
		l.closeOutResult(err, id, tool, ref)
		return err
	}
	return TaskRef{TaskID: id, RunID: id}, exec, nil
}

// closeOut records the run outcome: a suspension keeps the row working
// with a Suspended event, anything else appends the terminal event and
// finishes the run. The lease is dropped on every path, so a repeated
// close-out never appends a second event set. Close-out errors cannot
// reach a caller, so each dropped write is logged with the run id.
func (l *taskLauncherImpl) closeOut(err error, runID, flow string) {
	l.closeOutResult(err, runID, flow, "")
}

func (l *taskLauncherImpl) closeOutResult(err error, runID, flow, resultRef string) {
	l.mu.Lock()
	lease, ok := l.leases[runID]
	delete(l.leases, runID)
	delete(l.cancels, runID)
	l.mu.Unlock()
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), taskCloseBudget)
	defer cancel()
	var se *types.SuspendError
	if errors.As(err, &se) {
		if aerr := l.events.Append(ctx, runID, stores.Event{
			Payload: types.Suspended{Token: se.Token, Reason: se.Reason, Payload: se.Payload, WakeAt: se.WakeAt},
			Meta:    taskEventMeta(runID, flow),
		}); aerr != nil {
			slog.Warn("mcp: task suspension event not recorded", "run", runID, "err", aerr)
		}
		return
	}
	state, reason := stores.Finished, types.StopCompleted
	if err != nil {
		state, reason = stores.Failed, types.StopFailed
	}
	done := types.Done{Reason: reason}
	if state == stores.Finished && resultRef != "" {
		done.Result = json.RawMessage(resultRef)
	}
	if aerr := l.events.Append(ctx, runID, stores.Event{
		Payload: done,
		Meta:    taskEventMeta(runID, flow),
	}); aerr != nil {
		slog.Warn("mcp: task terminal event not recorded", "run", runID, "err", aerr)
	}
	if ferr := l.finishRun(ctx, lease, state, resultRef, runID); ferr != nil {
		slog.Warn("mcp: task run not finished", "run", runID, "state", TaskStatus(state), "err", ferr)
	}
}

func (l *taskLauncherImpl) finishRun(ctx context.Context, lease stores.Lease, state stores.RunState, resultRef, runID string) error {
	err := l.runs.Finish(ctx, lease, state, nil, resultRef)
	if err == nil || !errors.Is(err, types.ErrRunNotActive) {
		return err
	}
	tenant := l.ownerTenant(runID)
	run, berr := l.runByTask(ctx, tenant, runID)
	if berr != nil {
		return err
	}
	reclaimed, rerr := l.runs.Reclaim(ctx, run, stores.LeaseTTL)
	if rerr != nil {
		return err
	}
	return l.runs.Finish(ctx, reclaimed, state, nil, resultRef)
}

// Updates streams a task's events ordered by the store-assigned Seq.
// The stateless streamable transport rejects server-initiated GETs, so
// this pull surface is the only ordered-update channel.
func (l *taskLauncherImpl) Updates(ctx context.Context, taskID string, afterSeq int64) iter.Seq2[stores.Event, error] {
	return l.events.Read(ctx, taskID, afterSeq)
}

type tasksGetParams struct {
	sdk.ParamsBase
	TaskID   string `json:"taskId"`
	AfterSeq int64  `json:"afterSeq,omitempty"`
}

type taskUpdate struct {
	Seq    int64  `json:"seq"`
	Kind   string `json:"kind"`
	Status string `json:"status,omitempty"`
	WakeAt string `json:"wakeAt,omitempty"`
}

type tasksGetResult struct {
	sdk.ResultBase
	TaskID  string          `json:"taskId"`
	Status  string          `json:"status"`
	WakeAt  string          `json:"wakeAt,omitempty"`
	Seq     int64           `json:"seq"`
	Result  json.RawMessage `json:"result,omitempty"`
	Updates []taskUpdate    `json:"updates,omitempty"`
}

type tasksCancelResult struct {
	sdk.ResultBase
	TaskID string `json:"taskId"`
	Status string `json:"status"`
}

type tasksUpdatesResult struct {
	sdk.ResultBase
	TaskID  string       `json:"taskId"`
	Seq     int64        `json:"seq"`
	Updates []taskUpdate `json:"updates,omitempty"`
}

func (l *taskLauncherImpl) authorizeTask(ctx context.Context, taskID string) (string, error) {
	p, ok := types.PrincipalFrom(ctx)
	if !ok || p.Subject == "" || p.Tenant == "" {
		return "", &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "unknown task"}
	}
	l.mu.Lock()
	owner, has := l.owners[taskID]
	l.mu.Unlock()
	if has && (owner.subject != p.Subject || owner.tenant != p.Tenant) {
		return "", &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown task %q", taskID)}
	}
	return p.Tenant, nil
}

func (l *taskLauncherImpl) runByTask(ctx context.Context, tenant, taskID string) (stores.Run, error) {
	run, err := l.runs.ByOperation(ctx, tenant, taskID)
	if err == nil || tenant == "" || !errors.Is(err, stores.ErrRunNotFound) {
		return run, err
	}
	return l.runs.ByOperation(ctx, "", taskID)
}

func (l *taskLauncherImpl) isCancelled(taskID string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.cancelled[taskID]
}

func (l *taskLauncherImpl) cancelTask(taskID string) bool {
	l.mu.Lock()
	cancel := l.cancels[taskID]
	if cancel != nil {
		l.cancelled[taskID] = true
	}
	l.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	return true
}

func taskUpdatesFromEvents(ctx context.Context, l *taskLauncherImpl, taskID string, afterSeq int64, res *tasksGetResult) {
	for ev, err := range l.events.Read(ctx, taskID, 0) {
		if err != nil {
			break
		}
		if ev.Meta.Seq > res.Seq {
			res.Seq = ev.Meta.Seq
		}
		u := taskUpdate{Seq: ev.Meta.Seq, Kind: "event"}
		switch p := ev.Payload.(type) {
		case types.Suspended:
			u.Kind = "suspended"
			u.Status = TaskStatus(stores.Suspended)
			if !p.WakeAt.IsZero() {
				u.WakeAt = p.WakeAt.UTC().Format(time.RFC3339)
				res.WakeAt = u.WakeAt
			}
		case types.Done:
			u.Kind = "done"
			u.Status = TaskStatus(stores.Finished)
			if len(p.Result) > 0 {
				res.Result = p.Result
			}
		}
		if ev.Meta.Seq > afterSeq {
			res.Updates = append(res.Updates, u)
		}
	}
}

func registerTaskMethods(srv *sdk.Server, l *taskLauncherImpl) error {
	if err := registerTasksGet(srv, l); err != nil {
		return err
	}
	if err := sdk.AddReceivingCustomMethod(srv, MethodTasksCancel,
		func(ctx context.Context, ss *sdk.ServerSession, params *tasksGetParams) (*tasksCancelResult, error) {
			if params == nil || params.TaskID == "" {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "tasks/cancel requires taskId"}
			}
			tenant, err := l.authorizeTask(ctx, params.TaskID)
			if err != nil {
				return nil, err
			}
			run, err := l.runByTask(ctx, tenant, params.TaskID)
			if err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown task %q", params.TaskID)}
			}
			l.cancelTask(params.TaskID)
			status := "cancelled"
			if !l.isCancelled(params.TaskID) && run.State != stores.Running {
				status = TaskStatus(run.State)
			}
			return &tasksCancelResult{TaskID: params.TaskID, Status: status}, nil
		}); err != nil {
		return err
	}
	return sdk.AddReceivingCustomMethod(srv, MethodTasksUpdates,
		func(ctx context.Context, ss *sdk.ServerSession, params *tasksGetParams) (*tasksUpdatesResult, error) {
			if params == nil || params.TaskID == "" {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "tasks/updates requires taskId"}
			}
			tenant, err := l.authorizeTask(ctx, params.TaskID)
			if err != nil {
				return nil, err
			}
			if _, err := l.runByTask(ctx, tenant, params.TaskID); err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown task %q", params.TaskID)}
			}
			get := &tasksGetResult{TaskID: params.TaskID}
			taskUpdatesFromEvents(ctx, l, params.TaskID, params.AfterSeq, get)
			return &tasksUpdatesResult{TaskID: params.TaskID, Seq: get.Seq, Updates: get.Updates}, nil
		})
}

func registerTasksGet(srv *sdk.Server, l *taskLauncherImpl) error {
	return sdk.AddReceivingCustomMethod(srv, MethodTasksGet,
		func(ctx context.Context, ss *sdk.ServerSession, params *tasksGetParams) (*tasksGetResult, error) {
			if params == nil || params.TaskID == "" {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "tasks/get requires taskId"}
			}
			tenant, err := l.authorizeTask(ctx, params.TaskID)
			if err != nil {
				return nil, err
			}
			run, err := l.runByTask(ctx, tenant, params.TaskID)
			if err != nil {
				return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unknown task %q", params.TaskID)}
			}
			status := TaskStatus(run.State)
			if l.isCancelled(params.TaskID) && run.State != stores.Finished && run.State != stores.Failed {
				status = "cancelled"
			}
			res := &tasksGetResult{TaskID: params.TaskID, Status: status, Result: json.RawMessage(run.ResultRef)}
			if l.isCancelled(params.TaskID) && status == "failed" {
				res.Status = "cancelled"
			}
			taskUpdatesFromEvents(ctx, l, params.TaskID, params.AfterSeq, res)
			if len(res.Result) == 0 && run.ResultRef != "" {
				res.Result = json.RawMessage(run.ResultRef)
			}
			return res, nil
		})
}
