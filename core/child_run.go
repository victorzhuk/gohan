package gohan

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// errBorrowedRun refuses the row transitions an adopted child run must not
// write: its call boundary keeps the lease and closes the row.
var errBorrowedRun = errors.New("gohan: adopted child run is closed by its call boundary")

// leaseCell is the freshest lease of one run row. The call boundary's
// heartbeat renews it while the adopted run's lifecycle reads it, so the
// two never race on one value.
type leaseCell struct {
	mu sync.Mutex
	l  stores.Lease
}

func newLeaseCell(l stores.Lease) *leaseCell {
	return &leaseCell{l: l}
}

func (c *leaseCell) set(l stores.Lease) {
	c.mu.Lock()
	c.l = l
	c.mu.Unlock()
}

func (c *leaseCell) get() stores.Lease {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.l
}

// childRun is the private single-use capability a sub-flow call boundary
// mints once it started the child run row. The first eligible native
// Conversation.Send inside the child call claims it and drives that row
// under the boundary's lease. Nothing outside the call can reach it: the
// context key is unexported and only runSubflow mints the value.
type childRun struct {
	mu        sync.Mutex
	writeMu   sync.Mutex
	info      types.RunInfo
	principal types.Principal
	stack     *Stack
	runs      stores.Runs
	cell      *leaseCell
	sink      types.Sink
	branch    *chains.LimitsState
	costCap   float64
	capped    bool
	claimed   bool
	closed    bool
	costed    bool
	terminal  bool
}

// newChildRun mints the capability only when the boundary can lend a row:
// the stack has a runs store, the caller is itself a run, the child has a
// session, and a principal is present. Any other call lends nothing, so
// the child keeps starting a root run.
func newChildRun(ctx context.Context, s *Stack, info types.RunInfo) *childRun {
	if s == nil || s.stores.Runs == nil || info.ParentRunID == "" || info.SessionID == "" {
		return nil
	}
	p, ok := types.PrincipalFrom(ctx)
	if !ok {
		return nil
	}
	// The ambient scope slice stays caller-owned; the mint pins the set
	// adoption binds to against later slice mutations.
	p.Scopes = slices.Clone(p.Scopes)
	cr := &childRun{info: info, principal: p, stack: s, runs: s.stores.Runs}
	if sink, ok := types.SinkFrom(ctx); ok {
		cr.sink = sink
	}
	return cr
}

// claim takes the single shot. A second send in the same call, and any send
// after the call returned, reports false and starts a root run instead.
func (cr *childRun) claim() bool {
	cr.mu.Lock()
	defer cr.mu.Unlock()
	if cr.closed || cr.claimed {
		return false
	}
	cr.claimed = true
	return true
}

// close ends the relay window once the child call returned, so a run that
// outlives its call cannot reach the parent's stream: new relays and new
// borrowed terminal writes are refused, and the boundary's fallback reads
// the row's costed and terminal state only after close. A sink delivery
// already in flight is neither joined nor awaited.
func (cr *childRun) close() {
	cr.writeMu.Lock()
	defer cr.writeMu.Unlock()
	cr.mu.Lock()
	cr.closed = true
	cr.mu.Unlock()
}

// wroteTerminal marks that the borrowed store wrote the row's terminal
// transition, so the boundary falls back to nothing.
func (cr *childRun) wroteTerminal() {
	cr.mu.Lock()
	cr.terminal = true
	cr.mu.Unlock()
}

// terminalWritten reports whether the row already carries its exact
// terminal transition.
func (cr *childRun) terminalWritten() bool {
	cr.mu.Lock()
	defer cr.mu.Unlock()
	return cr.terminal
}

// terminalState reports the costed and terminal flags as one locked view,
// so the boundary's fallback decides over the state the borrowed write
// left instead of a torn pair.
func (cr *childRun) terminalState() (costed, terminal bool) {
	cr.mu.Lock()
	defer cr.mu.Unlock()
	return cr.costed, cr.terminal
}

// branchSpend reports the spend the child's ledger branch charged,
// descendant branches included. The lineage is branch-local: a concurrent
// sibling charging the shared tree never appears in it.
func (cr *childRun) branchSpend() float64 {
	if cr.branch == nil {
		return 0
	}
	return cr.branch.SubtreeCost()
}

// overCostCap reports the child's branch spend and whether it exceeded
// the call boundary's cost cap. A successful durable write must refuse
// before the row records a completion the boundary rejects.
func (cr *childRun) overCostCap() (float64, bool) {
	if !cr.capped || cr.branch == nil {
		return 0, false
	}
	spent := cr.branch.SubtreeCost()
	return spent, spent > cr.costCap
}

// recordBranchSpend writes the child's metered spend on its row before a
// terminal transition, the same cost-first order the boundary keeps. The
// spend recorder sets both totals absolutely; a store with only the cost
// recorder keeps the row's cost. One borrowed run records its spend once.
func (cr *childRun) recordBranchSpend(ctx context.Context) error {
	cr.mu.Lock()
	if cr.costed {
		cr.mu.Unlock()
		return nil
	}
	var spent float64
	var tokens int64
	if cr.branch != nil {
		spent, tokens = cr.branch.SubtreeCost(), cr.branch.SubtreeTokens()
	}
	cr.mu.Unlock()
	if spent <= 0 && tokens <= 0 {
		return nil
	}
	if rec, ok := cr.runs.(stores.RunSpendRecorder); ok {
		if err := rec.RecordSpend(ctx, cr.cell.get(), spent, tokens); err != nil {
			return fmt.Errorf("record adopted child spend: %w", err)
		}
		cr.mu.Lock()
		cr.costed = true
		cr.mu.Unlock()
		return nil
	}
	rec, ok := cr.runs.(stores.RunCostRecorder)
	if !ok || spent <= 0 {
		return nil
	}
	if err := rec.RecordCost(ctx, cr.cell.get(), spent); err != nil {
		return fmt.Errorf("record adopted child spend: %w", err)
	}
	cr.mu.Lock()
	cr.costed = true
	cr.mu.Unlock()
	return nil
}

// beginTerminalWrite fences one borrowed terminal write against close: it
// refuses once the boundary closed the row or a write already succeeded,
// and holds the fence until endTerminalWrite, so close and the boundary's
// fallback never overlap an in-flight cost plus terminal write. A store
// refusal inside the fence, such as a pending signal, leaves the later
// terminal retry open.
func (cr *childRun) beginTerminalWrite() bool {
	cr.writeMu.Lock()
	cr.mu.Lock()
	defer cr.mu.Unlock()
	if cr.closed || cr.terminal {
		cr.writeMu.Unlock()
		return false
	}
	return true
}

// endTerminalWrite releases the terminal fence.
func (cr *childRun) endTerminalWrite() {
	cr.writeMu.Unlock()
}

// relay delivers one recorded child payload to the sink the boundary
// captured. The capability itself refuses everything childRelayable
// rejects, so a token-bearing suspension or a terminal error never
// crosses to the parent partition even through a misplaced call. Emit
// runs outside the lock: delivery can block on the parent.
func (cr *childRun) relay(ctx context.Context, ev types.Event) {
	cr.mu.Lock()
	if cr.closed || cr.sink == nil || !childRelayable(ev) {
		cr.mu.Unlock()
		return
	}
	sink := cr.sink
	cr.mu.Unlock()
	sink.Emit(ctx, ev)
}

// childRelayable names the one payload a parent may carry from a child: a
// limit warning, which holds no child content. A NaN or infinite ratio
// would fail a JSON client on the parent surface.
func childRelayable(ev types.Event) bool {
	w, ok := ev.(types.LimitWarning)
	return ok && !math.IsNaN(w.Ratio) && !math.IsInf(w.Ratio, 0)
}

// comparableValue reports whether v compares with == without a panic: an
// interface is comparable only while its dynamic value is, and a struct or
// array stays comparable only while every nested interface value holds a
// comparable dynamic value at runtime.
func comparableValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Interface:
		return v.IsNil() || comparableValue(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			if !comparableValue(v.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Array:
		for i := range v.Len() {
			if !comparableValue(v.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Chan, reflect.Func, reflect.Map, reflect.Slice, reflect.UnsafePointer:
		return false
	}
	return true
}

// sameStore reports interface equality guarded by comparableValue, so a
// store whose dynamic value carries a nested interface value can never
// panic the eligibility check; uncomparable stores simply never match.
func sameStore(a, b stores.Runs) bool {
	if comparableValue(reflect.ValueOf(a)) && comparableValue(reflect.ValueOf(b)) {
		return a == b
	}
	return false
}

// sameScopes reports whether two scope sets hold the same members: order
// is not part of a set, and a nil set matches an empty one.
func sameScopes(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

type childRunKey struct{}

type adoptedKey struct{}

func withChildRun(ctx context.Context, cr *childRun) context.Context {
	return context.WithValue(ctx, childRunKey{}, cr)
}

func childRunFrom(ctx context.Context) *childRun {
	cr, _ := ctx.Value(childRunKey{}).(*childRun)
	return cr
}

func withAdoptedRun(ctx context.Context, cr *childRun) context.Context {
	return context.WithValue(ctx, adoptedKey{}, cr)
}

func adoptedFrom(ctx context.Context) *childRun {
	cr, _ := ctx.Value(adoptedKey{}).(*childRun)
	return cr
}

// lifecycleRuns binds the store and lease a run's lifecycle holds. An
// adopted child run holds the borrowed store instead: it writes its exact
// terminal transition and metered spend on the real row under the cell's
// lease, while the boundary keeps the start, the heartbeat and the
// fallback close.
func lifecycleRuns(ctx context.Context, r stores.Runs, l stores.Lease) LifecycleOption {
	return func(lc *Lifecycle) {
		lc.runs, lc.lease = r, l
		if cr := adoptedFrom(ctx); cr != nil {
			lc.runs = lentRuns{cr: cr}
		}
	}
}

// lentRuns is the store an adopted child run's lifecycle holds. The
// boundary owns the row's lifecycle fencing, so the borrower never starts,
// reclaims or resumes it. Finish and Suspend forward the exact transition
// to the real row under the cell's lease — after the metered spend, the
// same cost-first order the boundary keeps — so the row is terminal before
// the child publishes its terminal event, and a pending steer still
// refuses the finish until the lifecycle drains it. The write fence
// serializes both with close: after it, or after a write already
// succeeded, they report errBorrowedRun. Heartbeat answers from
// the lease cell without a store call, Drain reads the mailbox under the
// current lease, and the store-wide reads pass through unchanged.
type lentRuns struct{ cr *childRun }

var _ stores.Runs = lentRuns{}

func (l lentRuns) Start(context.Context, stores.Run, time.Duration) (stores.Lease, error) {
	return stores.Lease{}, errBorrowedRun
}

func (l lentRuns) Heartbeat(context.Context, stores.Lease) (stores.Lease, error) {
	return l.cr.cell.get(), nil
}

func (l lentRuns) Suspend(ctx context.Context, _ stores.Lease, token types.ResumeToken) error {
	if !l.cr.beginTerminalWrite() {
		return errBorrowedRun
	}
	defer l.cr.endTerminalWrite()
	if err := l.cr.recordBranchSpend(ctx); err != nil {
		return err
	}
	if err := l.cr.runs.Suspend(ctx, l.cr.cell.get(), token); err != nil {
		return err
	}
	l.cr.wroteTerminal()
	return nil
}

func (l lentRuns) Resuming(context.Context, string, time.Duration) (stores.Lease, error) {
	return stores.Lease{}, errBorrowedRun
}

func (l lentRuns) Finish(ctx context.Context, _ stores.Lease, state stores.RunState, uncertain []types.CallKey, resultRef string) error {
	if !l.cr.beginTerminalWrite() {
		return errBorrowedRun
	}
	defer l.cr.endTerminalWrite()
	if err := l.cr.recordBranchSpend(ctx); err != nil {
		return err
	}
	if state == stores.Finished {
		if spent, over := l.cr.overCostCap(); over {
			if err := l.cr.runs.Finish(ctx, l.cr.cell.get(), stores.Failed, nil, ""); err != nil {
				return err
			}
			l.cr.wroteTerminal()
			return &types.LimitExceededError{Limit: "MaxCost", Value: spent}
		}
	}
	if err := l.cr.runs.Finish(ctx, l.cr.cell.get(), state, uncertain, resultRef); err != nil {
		return err
	}
	l.cr.wroteTerminal()
	return nil
}

func (l lentRuns) ByOperation(ctx context.Context, tenant, operationID string) (stores.Run, error) {
	return l.cr.runs.ByOperation(ctx, tenant, operationID)
}

func (l lentRuns) Stale(ctx context.Context, staleAfter time.Duration, limit int) ([]stores.Run, error) {
	return l.cr.runs.Stale(ctx, staleAfter, limit)
}

func (l lentRuns) Reclaim(context.Context, stores.Run, time.Duration) (stores.Lease, error) {
	return stores.Lease{}, errBorrowedRun
}

func (l lentRuns) Signal(ctx context.Context, runID string, s stores.Signal) error {
	return l.cr.runs.Signal(ctx, runID, s)
}

func (l lentRuns) Drain(ctx context.Context, _ stores.Lease) ([]stores.Signal, error) {
	return l.cr.runs.Drain(ctx, l.cr.cell.get())
}

func (l lentRuns) Notices(ctx context.Context, limit int) ([]types.RunNotice, error) {
	return l.cr.runs.Notices(ctx, limit)
}

func (l lentRuns) AckNotice(ctx context.Context, id string) error {
	return l.cr.runs.AckNotice(ctx, id)
}

// dropSink is the sink an adopted child runs under: its component events
// stay on its own partition, and only a recorded limit warning crosses to
// the parent through childRun.relay.
type dropSink struct{}

func (dropSink) Emit(context.Context, types.Event) {}
