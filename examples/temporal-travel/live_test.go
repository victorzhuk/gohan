// live_test.go witnesses the temporal-travel story against a real
// Temporal server: a failed attempt is retried by the engine onto the
// recorded operation, which answers with its stored result instead of
// booking twice, and two workflows racing one operation through two
// proven worker instances are refused by the shared Run store, so the
// effect count stays at one. The booking is the example's real governed
// run: every delivery drives a fresh Trip over the shared stores — the
// scripted model, the journaled tools, the approval ask and the
// traveler's signal — and the store's typed admission decides whether a
// delivery books, joins the recorded run or is refused. The bounded
// storm from testkit/loadtest runs in the background while the witness
// drives the engine, with a precise overlap proof: every worker's
// lifetime intersects the live window and every worker completes at
// least one storm round inside it. Provisioning sets
// LIVE_TEMPORAL_ENDPOINT and records LIVE_TEMPORAL_VERSION; without the
// server the witness skips, without the recorded version it fails, and
// a skipped witness never counts as a pass.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/testkit/loadtest"
)

// liveLoad is the bounded background storm: loadtest.Run workers storm
// gohan's journal and runs ports under a fault-injected schedule while
// the witness drives its engine, and the driver stops at cancellation.
// Round counts are tracked per worker, so the overlap proof can count
// the rounds that ran inside the witness window.
type liveLoad struct {
	faults    *loadtest.Faults
	results   chan []loadtest.Result
	cancel    context.CancelFunc
	workers   int
	perWorker []atomic.Int64
	marks     []int64
	seq       atomic.Int64
}

func startLiveLoad() *liveLoad {
	workers := 2 * runtime.GOMAXPROCS(0)
	if workers > 16 {
		workers = 16
	}
	if workers < 2 {
		workers = 2
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &liveLoad{
		faults:    loadtest.NewFaults(),
		results:   make(chan []loadtest.Result, 1),
		cancel:    cancel,
		workers:   workers,
		perWorker: make([]atomic.Int64, workers),
	}
	l.faults.FailNext(loadtest.PortJournal, 1)
	go func() {
		l.results <- loadtest.Run(ctx, workers, func(wctx context.Context, i int) error {
			for {
				if wctx.Err() != nil {
					return nil
				}
				err := liveStormRound(wctx, l.faults, l.seq.Add(1))
				switch {
				case err == nil:
					l.perWorker[i].Add(1)
				case errors.Is(err, loadtest.ErrUnavailable):
					// The injected outage: the next round retries on a
					// fresh key, the storm proves the replay path.
				default:
					return err
				}
			}
		})
	}()
	return l
}

// liveStormRound runs one journal-and-runs round-trip over fault-wrapped
// memory stores, the same mechanism the core disconnect storm uses.
func liveStormRound(ctx context.Context, f *loadtest.Faults, seq int64) error {
	runs := stores.NewMemoryRuns(stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
		p, ok := types.PrincipalFrom(ctx)
		return types.RunInfo{Principal: p}, ok
	}))
	journal := stores.NewMemoryJournal()
	st := loadtest.Wrap(stores.Stores{Runs: runs, Journal: journal}, f, loadtest.PortJournal)
	session := fmt.Sprintf("storm-%d", seq)
	ctx = types.WithPrincipal(ctx, types.Principal{Tenant: "acme", Subject: "storm-worker"})
	run := stores.Run{
		SessionID:   session,
		RunID:       "run-" + session,
		RootRunID:   "run-" + session,
		OperationID: session,
		Flow:        "storm",
		Backend:     "scripted",
		StartedAt:   time.Now(),
		Heartbeat:   time.Now(),
	}
	lease, err := st.Runs.Start(ctx, run, stores.LeaseTTL)
	if err != nil {
		return err
	}
	if _, err := st.Runs.Heartbeat(ctx, lease); err != nil {
		return err
	}
	if err := st.Runs.Finish(ctx, lease, stores.Finished, nil, ""); err != nil {
		return err
	}
	args := json.RawMessage(`{"storm":true}`)
	key := types.CallKey{SessionID: session, CallID: "call-1"}
	_, created, err := st.Journal.Reserve(ctx, key, "storm.tool", std.CanonicalFingerprint("storm.tool", args), args)
	if err != nil {
		return err
	}
	if !created {
		return nil
	}
	return st.Journal.Complete(ctx, key, types.ToolResult{ID: key.CallID, Outcome: types.Succeeded})
}

// markStorm snapshots the per-worker round counters at the witness
// window's opening, so the overlap proof counts only the rounds that
// ran inside the window.
func (l *liveLoad) markStorm() {
	l.marks = make([]int64, len(l.perWorker))
	for i := range l.perWorker {
		l.marks[i] = l.perWorker[i].Load()
	}
}

// assertOverlap proves the storm is nonzero, bounded, and precisely
// overlapped the live window: the window runs from its opening to the
// cancellation's drain, every worker's lifetime intersects it, every
// worker completed at least one storm round inside it — the per-worker
// delta over the opening snapshot — and exactly the injected journal
// outage fired.
func (l *liveLoad) assertOverlap(t *testing.T, from time.Time) {
	t.Helper()
	var rs []loadtest.Result
	select {
	case rs = <-l.results:
	case <-time.After(5 * time.Second):
		t.Fatal("background storm workers did not stop within 5s of cancellation")
	}
	if n := l.faults.Failures(loadtest.PortJournal); n != 1 {
		t.Fatalf("storm journal outages = %d, want exactly the injected 1", n)
	}
	l.faults.Clear(loadtest.PortJournal)
	done := time.Now()
	if len(rs) != l.workers {
		t.Fatalf("storm returned %d worker results, want %d", len(rs), l.workers)
	}
	for _, r := range rs {
		if r.Err != nil {
			t.Fatalf("storm worker %d: %v", r.Index, r.Err)
		}
		if !r.Started.Before(done) || !r.Done.After(from) {
			t.Fatalf("storm worker %d ran %v..%v, want overlap with the live window from %v", r.Index, r.Started, r.Done, from)
		}
		if inWindow := l.perWorker[r.Index].Load() - l.marks[r.Index]; inWindow < 1 {
			t.Fatalf("storm worker %d completed %d rounds inside the live window, want at least 1", r.Index, inWindow)
		}
	}
	var rounds int64
	for i := range l.perWorker {
		rounds += l.perWorker[i].Load()
	}
	t.Logf("background load: %d workers, %d storm rounds, 1 injected journal outage, every worker ran rounds inside the live window", l.workers, rounds)
}

// The wire reason the witness maps the store's typed duplicate admission
// to. A typed store error cannot keep its Go identity across the engine's
// serialization, so the refusal carries the sentinel's name as the
// application error reason and the client asserts that.
const reasonOperationExists = "OperationExists" // stores.OperationExistsError

// liveAttempt is one governed attempt a worker instance served: the
// marker names the worker, session names the workflow execution that
// drove it, joined marks a redelivery that reattached to the recorded
// operation, refused marks a duplicate the store's typed admission
// turned away, and runID carries the recorded run the store named.
type liveAttempt struct {
	key     string
	session string
	worker  string
	joined  bool
	refused bool
	reason  string
	runID   string
	result  string
}

// liveTravel is the witness's booking composition: the example's
// governed Trip over one shared store set and the trip's counting
// booking tool. Every delivery drives a fresh Trip wiring over those
// stores, the way a second process re-enters, and the store's typed
// admission decides what the delivery sees. The attempts slice only
// records what the composition decided, for the assertions to read.
type liveTravel struct {
	mu       sync.Mutex
	trip     *Trip
	retried  map[string]bool
	raceKey  string
	race     *liveBarrier
	attempts []liveAttempt
}

func newLiveTravel() *liveTravel {
	return &liveTravel{
		trip:    NewTrip(NewLiveFlags(map[string]any{"booking.online": true})),
		retried: map[string]bool{},
	}
}

// bookFor binds the governed booking to one worker instance's marker,
// so the assertions can prove which worker instances served attempts.
func (a *liveTravel) bookFor(marker string) func(context.Context, string) (string, error) {
	return func(ctx context.Context, key string) (string, error) {
		return a.book(ctx, key, marker)
	}
}

// book executes the booking the example's governed flow drives on a
// real engine: the stable operation id keys the shared store through
// the conversation's idempotency admission, the effect runs once behind
// the recorded run through the real booking tool, and the store's own
// decisions decide what a second arrival sees. The engine's redelivery
// of this workflow's own attempt joins the recorded run's result; a
// different workflow racing the operation is refused before any event
// is emitted. Both keep the effect count at one.
func (a *liveTravel) book(ctx context.Context, key, marker string) (string, error) {
	a.awaitRace(ctx, key)
	session := activity.GetInfo(ctx).WorkflowExecution.ID
	ctx = gohan.WithIdempotencyKey(ctx, key)
	res, err := a.deliver(ctx, session, key)
	if err != nil {
		return "", err
	}
	if res.foreign != "" {
		// A different execution owns the operation: Send refused the
		// foreign replay before emitting an event, and the trusted
		// store lookup confirmed the winner. The wire refusal stays
		// silent about the winner's run id.
		a.observe(liveAttempt{key: key, session: session, worker: marker, refused: true, reason: reasonOperationExists, runID: res.foreign})
		return "", liveRefusal(key)
	}
	if res.done && !res.ask {
		// The engine redelivered this workflow's own attempt: the
		// recorded run's events answered instead of booking again.
		a.observe(liveAttempt{key: key, session: session, worker: marker, joined: true, runID: res.runID, result: res.result})
		return res.result, nil
	}
	if !res.ask {
		return "", fmt.Errorf("delivery on %s produced neither the booking ask nor a recorded result", session)
	}
	a.observe(liveAttempt{key: key, session: session, worker: marker, result: res.result})
	if a.consumeTransient(key) {
		// The transient gateway error fires only after the governed
		// run completed and recorded its result, so the engine's
		// real retry lands on the recorded operation, never before
		// the effect.
		return "", fmt.Errorf("booking gateway unavailable for %s", key)
	}
	return res.result, nil
}

// liveDelivery is one governed delivery's outcome: the closing result
// the run or its recorded events answered with, whether the booking ask
// surfaced for this delivery, whether a recorded result arrived, the
// run the store named for the operation, and that run's id when a
// different execution recorded the operation.
type liveDelivery struct {
	result  string
	ask     bool
	done    bool
	runID   string
	foreign string
}

// deliver drives one governed booking delivery over fresh live wiring
// and the witness's shared stores — the example's real run and approval
// path: Send runs the scripted model and the journaled tools to the
// booking ask, and the traveler's approval settles it. A duplicate
// operation from this same execution reattaches to the recorded run's
// events. A foreign replay's Send refuses with types.ErrSessionForbidden
// before emitting any event, so the delivery resolves that refusal only
// through the trusted store's ByOperation lookup: the exact key must be
// recorded to a different session. A foreign delivery that succeeds, or
// a refusal after any emitted event, fails the witness.
func (a *liveTravel) deliver(ctx context.Context, session, key string) (liveDelivery, error) {
	probe, err := a.trip.probe()
	if err != nil {
		return liveDelivery{}, err
	}
	res := liveDelivery{}
	var token types.ResumeToken
	emitted := 0
	for ev, err := range probe.conv.Send(probe.ctx(ctx), session, types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: "Book the Paris->Tokyo flight."}},
	}) {
		if err != nil {
			if !errors.Is(err, types.ErrSessionForbidden) {
				return res, err
			}
			if emitted > 0 {
				return res, fmt.Errorf("delivery on %s was refused after emitting %d events: %w", session, emitted, err)
			}
			rec, lerr := a.recordedRun(ctx, key)
			if lerr != nil {
				return res, fmt.Errorf("delivery on %s refused and recorded operation lookup failed: %w: %w", session, err, lerr)
			}
			if rec.OperationID != key || rec.SessionID == session {
				return res, fmt.Errorf("delivery on %s refused but operation %s is not owned by a foreign session: %w", session, key, err)
			}
			res.foreign = rec.RunID
			return res, nil
		}
		emitted++
		switch e := ev.(type) {
		case types.Suspended:
			res.ask, token = true, e.Token
		case types.AssistantMessage:
			if t := messageText(e.Message); t != "" {
				res.result = t
			}
		case types.Done:
			// A recorded result answered the delivery: the replayed
			// ask was already settled, so its token stays spent.
			res.done, res.ask, token = true, false, ""
		}
	}
	rec, err := a.recordedRun(ctx, key)
	if err != nil {
		return res, err
	}
	res.runID = rec.RunID
	if rec.SessionID != session {
		return res, fmt.Errorf("delivery on %s succeeded for operation %s recorded to session %s, want a refusal", session, key, rec.SessionID)
	}
	if !res.ask {
		return res, nil
	}
	for ev, err := range probe.conv.Resume(probe.ctx(ctx), token, gohan.Approve()) {
		if err != nil {
			return res, err
		}
		switch e := ev.(type) {
		case types.AssistantMessage:
			if t := messageText(e.Message); t != "" {
				res.result = t
			}
		case types.Done:
			res.done = true
		}
	}
	return res, nil
}

// messageText returns the message's first non-empty text block, the
// closing reply a completed booking run answers with.
func messageText(m types.Message) string {
	for _, b := range m.Blocks {
		if t, ok := b.(types.Text); ok && t.Text != "" {
			return t.Text
		}
	}
	return ""
}

// recordedRun reads the run the shared store records for the operation:
// the persisted identity the composition's duplicate admission
// translates raced and retried deliveries against. The trip's runs
// store records under the store's default tenant, so the lookup uses
// it.
func (a *liveTravel) recordedRun(ctx context.Context, key string) (stores.Run, error) {
	return a.trip.runs.ByOperation(ctx, "", key)
}

// liveRefusal carries a governed refusal across the wire: the
// non-retryable application error's reason names the sentinel, so the
// loser fails instead of retrying a refusal that cannot change. The
// message stays silent about the winning run's id.
func liveRefusal(key string) error {
	return temporal.NewApplicationErrorWithOptions(
		fmt.Sprintf("operation %s is already recorded", key),
		reasonOperationExists,
		temporal.ApplicationErrorOptions{NonRetryable: true},
	)
}

// failTransient seeds key so its first attempt fails only after the
// governed operation completed and recorded its result: the engine's
// retry then arrives at a recorded operation.
func (a *liveTravel) failTransient(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.retried[key] = true
}

func (a *liveTravel) consumeTransient(key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.retried[key] {
		return false
	}
	delete(a.retried, key)
	return true
}

func (a *liveTravel) observe(at liveAttempt) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.attempts = append(a.attempts, at)
}

func (a *liveTravel) attemptsFor(key string) []liveAttempt {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []liveAttempt
	for _, at := range a.attempts {
		if at.key == key {
			out = append(out, at)
		}
	}
	return out
}

// bookedCount reports the booking tool's total, the actual effect
// counter the assertions take deltas over.
func (a *liveTravel) bookedCount() int {
	a.trip.rt.mu.Lock()
	defer a.trip.rt.mu.Unlock()
	return a.trip.rt.bookings
}

// servedBy reports whether each worker instance has served at least one
// governed attempt.
func (a *liveTravel) servedBy() (bool, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w1, w2 := false, false
	for _, at := range a.attempts {
		switch at.worker {
		case "worker-1":
			w1 = true
		case "worker-2":
			w2 = true
		}
	}
	return w1, w2
}

// proveWorkers drives pairs of concurrent warmup bookings until both
// worker instances have served a governed attempt, so the duplicate
// race below runs on two polling workers rather than one. The markers
// the served attempts carry are the proof.
func (a *liveTravel) proveWorkers(ctx context.Context, t *testing.T, c client.Client, queue string) {
	t.Helper()
	stamp := time.Now().UnixNano()
	deadline := time.Now().Add(20 * time.Second)
	so := client.StartWorkflowOptions{TaskQueue: queue, WorkflowExecutionTimeout: 30 * time.Second}
	for i := 0; time.Now().Before(deadline); i++ {
		var wg sync.WaitGroup
		for j := range 2 {
			wg.Add(1)
			go func(i, j int) {
				defer wg.Done()
				key := fmt.Sprintf("travel-live-proof-%d-%d-%d", stamp, i, j)
				if _, err := liveRunTravel(ctx, c, so, key); err != nil {
					t.Errorf("warmup booking %s: %v", key, err)
				}
			}(i, j)
		}
		wg.Wait()
		if w1, w2 := a.servedBy(); w1 && w2 {
			return
		}
	}
	t.Fatal("warmup bookings never reached both worker instances: the duplicate race would run on one worker")
}

// armRace arms the barrier: the next arrivals for key wait for each
// other, so their governed Starts race on the shared Run store instead
// of serializing behind the task queue.
func (a *liveTravel) armRace(key string, total int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.raceKey, a.race = key, newLiveBarrier(total)
}

func (a *liveTravel) disarmRace(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.raceKey == key {
		a.raceKey, a.race = "", nil
	}
}

func (a *liveTravel) awaitRace(ctx context.Context, key string) {
	a.mu.Lock()
	b, armed := a.race, a.raceKey == key
	a.mu.Unlock()
	if armed {
		b.wait(ctx)
	}
}

// liveBarrier holds concurrent same-operation attempts until all of
// them arrived, so their governed Starts overlap on the shared Run
// store. The wait is bounded: an attempt that never meets its peers
// proceeds alone and the race assertions fail loudly.
type liveBarrier struct {
	mu      sync.Mutex
	once    sync.Once
	arrived int
	total   int
	release chan struct{}
}

func newLiveBarrier(total int) *liveBarrier {
	return &liveBarrier{total: total, release: make(chan struct{})}
}

// wait closes release exactly once, so a retried arrival after the
// peers already released cannot panic the test.
func (b *liveBarrier) wait(ctx context.Context) {
	b.mu.Lock()
	b.arrived++
	if b.arrived >= b.total {
		b.once.Do(func() { close(b.release) })
	}
	b.mu.Unlock()
	select {
	case <-b.release:
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
	}
}

// liveTravelWorkflow drives one booking through the real engine: one
// activity call under the engine's retry, the way the example's governed
// run drives one booking step.
func liveTravelWorkflow(ctx workflow.Context, key string) (string, error) {
	ao := workflow.ActivityOptions{
		StartToCloseTimeout: 30 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval:    100 * time.Millisecond,
			BackoffCoefficient: 2,
			MaximumAttempts:    3,
		},
	}
	ctx = workflow.WithActivityOptions(ctx, ao)
	var out string
	if err := workflow.ExecuteActivity(ctx, "Book", key).Get(ctx, &out); err != nil {
		return "", err
	}
	return out, nil
}

func liveRunTravel(ctx context.Context, c client.Client, so client.StartWorkflowOptions, key string) (string, error) {
	run, err := c.ExecuteWorkflow(ctx, so, liveTravelWorkflow, key)
	if err != nil {
		return "", err
	}
	var out string
	err = run.Get(ctx, &out)
	return out, err
}

func liveTemporalReady(t *testing.T, c client.Client) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, err := c.CheckHealth(ctx, &client.CheckHealthRequest{})
		cancel()
		if err == nil {
			return
		}
		lastErr = err
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("temporal server not ready within 60s: %v", lastErr)
}

func TestTemporalTravelLive(t *testing.T) {
	endpoint := os.Getenv("LIVE_TEMPORAL_ENDPOINT")
	if endpoint == "" {
		t.Skipf("LIVE_TEMPORAL_ENDPOINT is not set: provision the server to run the live temporal witness")
	}
	version := os.Getenv("LIVE_TEMPORAL_VERSION")
	if version == "" {
		t.Fatal("LIVE_TEMPORAL_VERSION is not set: the live witness requires the real server version provisioning records")
	}
	ctx := t.Context()
	c, err := client.Dial(client.Options{HostPort: endpoint, Namespace: "default"})
	if err != nil {
		t.Fatalf("temporal client: %v", err)
	}
	defer c.Close()
	liveTemporalReady(t, c)

	queue := fmt.Sprintf("travel-live-%d", time.Now().UnixNano())
	travel := newLiveTravel()
	w := worker.New(c, queue, worker.Options{})
	w.RegisterWorkflow(liveTravelWorkflow)
	w.RegisterActivityWithOptions(travel.bookFor("worker-1"), activity.RegisterOptions{Name: "Book"})
	if err := w.Start(); err != nil {
		t.Fatalf("worker 1: %v", err)
	}
	defer w.Stop()

	load := startLiveLoad()
	t.Run("performance.live-temporal-travel-under-load", func(t *testing.T) {
		t.Logf("server version: %s", version)
		from := time.Now()
		load.markStorm()
		t.Run("engines.redelivery-returns-the-same-result", func(t *testing.T) {
			id := fmt.Sprintf("travel-live-redelivery-%d", time.Now().UnixNano())
			travel.failTransient(id)
			so := client.StartWorkflowOptions{
				ID:                       id,
				TaskQueue:                queue,
				WorkflowIDReusePolicy:    enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
				WorkflowExecutionTimeout: 30 * time.Second,
			}
			booked := travel.bookedCount()
			first, err := liveRunTravel(ctx, c, so, id)
			if err != nil {
				t.Fatalf("first run: %v", err)
			}
			if first == "" {
				t.Fatal("first run returned no result")
			}
			if n := travel.bookedCount() - booked; n != 1 {
				t.Fatalf("first run booked %d times, want 1", n)
			}
			// The engine redelivered the failed attempt onto the
			// recorded operation: the governed admission attached the
			// redelivery to the recorded run, whose stored events
			// answered with the same result, so the effect count stayed
			// at one.
			attempts := travel.attemptsFor(id)
			if len(attempts) != 2 {
				t.Fatalf("recorded %d attempts, want the failed one and its redelivery", len(attempts))
			}
			if attempts[0].joined || attempts[0].refused {
				t.Fatalf("first attempt %+v, want the fresh booking", attempts[0])
			}
			if attempts[0].result != first {
				t.Fatalf("fresh attempt recorded %q, want the run's result %q", attempts[0].result, first)
			}
			joined := attempts[1]
			if !joined.joined {
				t.Fatalf("redelivered attempt %+v, want a join on the stored operation", joined)
			}
			rec, err := travel.recordedRun(ctx, id)
			if err != nil {
				t.Fatalf("recorded run: %v", err)
			}
			if rec.SessionID != id {
				t.Fatalf("operation recorded to session %q, want %q", rec.SessionID, id)
			}
			if joined.runID != rec.RunID {
				t.Fatalf("join captured run %q, want the recorded %q", joined.runID, rec.RunID)
			}
			if joined.result != first {
				t.Fatalf("join returned %q, want the stored %q", joined.result, first)
			}
			// The engine's recorded run still answers with the
			// governed result: the operation's stored answer is what
			// both the redelivery and a later read see.
			var replay string
			if err := c.GetWorkflow(ctx, id, "").Get(ctx, &replay); err != nil {
				t.Fatalf("recorded run: %v", err)
			}
			if replay != first {
				t.Fatalf("recorded run returned %q, want the first %q", replay, first)
			}
			if n := travel.bookedCount() - booked; n != 1 {
				t.Fatalf("redelivery booked %d times, want 1", n)
			}
		})
		t.Run("engines.duplicate-workers", func(t *testing.T) {
			w2 := worker.New(c, queue, worker.Options{})
			w2.RegisterWorkflow(liveTravelWorkflow)
			w2.RegisterActivityWithOptions(travel.bookFor("worker-2"), activity.RegisterOptions{Name: "Book"})
			if err := w2.Start(); err != nil {
				t.Fatalf("worker 2: %v", err)
			}
			defer w2.Stop()
			travel.proveWorkers(ctx, t, c, queue)

			// Two distinct workflow ids race one operation: the
			// barrier holds their attempts until both arrived, so the
			// governed Starts overlap on the shared Run store. A
			// rejected duplicate workflow id alone would prove nothing
			// about the store.
			key := fmt.Sprintf("travel-live-dup-%d", time.Now().UnixNano())
			ids := []string{key + "-a", key + "-b"}
			travel.armRace(key, 2)
			booked := travel.bookedCount()
			results := make([]string, len(ids))
			errs := make([]error, len(ids))
			var wg sync.WaitGroup
			for i := range ids {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					// The execution id is per racer; the operation key
					// is the shared one, so the governed Starts
					// overlap on the same store admission.
					so := client.StartWorkflowOptions{
						ID:                       ids[i],
						TaskQueue:                queue,
						WorkflowExecutionTimeout: 30 * time.Second,
					}
					results[i], errs[i] = liveRunTravel(ctx, c, so, key)
				}(i)
			}
			wg.Wait()
			travel.disarmRace(key)

			attempts := travel.attemptsFor(key)
			if len(attempts) != 2 {
				t.Fatalf("recorded %d race attempts, want both same-operation invocations", len(attempts))
			}
			var winner, refused *liveAttempt
			for i := range attempts {
				at := &attempts[i]
				switch {
				case at.joined:
					t.Fatalf("attempt on %s joined a foreign workflow's operation %+v, want refusal", at.session, at)
				case at.refused:
					if refused != nil {
						t.Fatalf("second refused attempt %+v, want exactly one refusal", at)
					}
					refused = at
				default:
					if winner != nil {
						t.Fatalf("second effecting attempt %+v, want exactly one booking", at)
					}
					winner = at
				}
			}
			if winner == nil || refused == nil {
				t.Fatalf("race outcomes effected=%v refused=%v, want one booking and one refusal", winner, refused)
			}
			winnerID := winner.session
			if winnerID == refused.session {
				t.Fatalf("both race attempts on session %q, want the two racing executions", winnerID)
			}
			wi := slices.Index(ids, winnerID)
			if wi < 0 {
				t.Fatalf("winning attempt on unknown session %q", winnerID)
			}
			if errs[wi] != nil {
				t.Fatalf("winning run %s: %v", winnerID, errs[wi])
			}
			if results[wi] == "" || results[wi] != winner.result {
				t.Fatalf("winning run %s returned %q, want the governed result %q", winnerID, results[wi], winner.result)
			}
			// The loser gets the governed refusal the store's typed
			// admission delivered: the wire reason names the sentinel
			// and stays silent about the winner's run, while the
			// trusted store lookup names it.
			var app *temporal.ApplicationError
			li := 1 - wi
			if !errors.As(errs[li], &app) || app.Type() != reasonOperationExists {
				t.Fatalf("losing run %s error %v, want the governed OperationExists refusal", ids[li], errs[li])
			}
			if refused.reason != app.Type() {
				t.Fatalf("refusal recorded as %q, want the wire's %q", refused.reason, app.Type())
			}
			rec, err := travel.recordedRun(ctx, key)
			if err != nil {
				t.Fatalf("recorded run: %v", err)
			}
			if rec.SessionID != winnerID || refused.runID != rec.RunID {
				t.Fatalf("refusal named run %q on session %q, want the winner %s recorded as %q", refused.runID, rec.SessionID, winnerID, rec.RunID)
			}
			if strings.Contains(errs[li].Error(), rec.RunID) {
				t.Fatalf("refusal error %q discloses the winner run id %q", errs[li], rec.RunID)
			}
			if n := travel.bookedCount() - booked; n != 1 {
				t.Fatalf("duplicate workers booked %d times, want exactly 1", n)
			}
		})
		load.cancel()
		load.assertOverlap(t, from)
	})
}
