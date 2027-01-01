// live_test.go witnesses the camunda-invoice story against a real Zeebe
// broker: a job processed but never acknowledged is redelivered by the
// engine under the same key and the recorded run answers off the run row
// instead of a second send, and two workers that end up holding the same
// operation execute the work item exactly once, the loser refused with
// the typed refusal. The bounded storm from testkit/loadtest drives
// gohan's fault-wrapped memory stores in the background while the witness
// drives the engine. Provisioning sets LIVE_CAMUNDA_ENDPOINT and records
// LIVE_CAMUNDA_VERSION; without the broker the witness skips, and a
// skipped witness never counts as a pass.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/camunda-community-hub/zeebe-client-go/v8/pkg/entities"
	"github.com/camunda-community-hub/zeebe-client-go/v8/pkg/zbc"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/testkit/loadtest"
)

// liveLoad is the bounded background storm: loadtest.Run workers storm
// gohan's journal and runs ports under a fault-injected schedule while
// the witness drives its engine, and the driver stops at cancellation.
type liveLoad struct {
	faults  *loadtest.Faults
	results chan []loadtest.Result
	cancel  context.CancelFunc
	workers int
	rounds  atomic.Int64
	seq     atomic.Int64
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
		faults:  loadtest.NewFaults(),
		results: make(chan []loadtest.Result, 1),
		cancel:  cancel,
		workers: workers,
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
					l.rounds.Add(1)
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

// assertOverlap proves the storm is nonzero, bounded, and overlapped the
// live window: every worker's execution window brackets the interval from
// `from` to the cancellation, each worker completed at least one round,
// and exactly the injected journal outage fired before a bounded 5s
// shutdown. The rounds drive fault-wrapped memory stores, so the overlap
// proves exactly-once bookkeeping under scheduler and CPU contention with
// the witness goroutines; it loads no broker and shares no stores with
// the engine cases.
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
	}
	if rounds := l.rounds.Load(); rounds < int64(l.workers) {
		t.Fatalf("storm completed %d rounds across %d workers, want at least one per worker", rounds, l.workers)
	}
	t.Logf("background load: %d workers, %d storm rounds, 1 injected journal outage, overlapping the live window", l.workers, l.rounds.Load())
}

// liveZeebeReady polls the gateway topology until at least one broker
// answers and returns its protocol-reported broker version.
func liveZeebeReady(t *testing.T, c zbc.Client) string {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		topo, err := c.NewTopologyCommand().Send(ctx)
		cancel()
		if err == nil && len(topo.GetBrokers()) > 0 {
			return topo.GetBrokers()[0].GetVersion()
		}
		if err != nil {
			lastErr = err
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("zeebe gateway not ready within 60s: %v", lastErr)
	return ""
}

// liveDeployInvoiceProcess deploys a one-task process whose service task
// is unique to this run, so the two cases hold their own job types.
func liveDeployInvoiceProcess(t *testing.T, c zbc.Client, stamp int64) string {
	t.Helper()
	processID := fmt.Sprintf("live-invoice-%d", stamp)
	bpmn := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<bpmn:definitions xmlns:bpmn="http://www.omg.org/spec/BPMN/20100524/MODEL" xmlns:zeebe="http://camunda.org/schema/zeebe/1.0" id="defs-%[1]s" targetNamespace="http://bpmn.io/schema/bpmn">
  <bpmn:process id="%[1]s" isExecutable="true">
    <bpmn:startEvent id="s"><bpmn:outgoing>f1</bpmn:outgoing></bpmn:startEvent>
    <bpmn:sequenceFlow id="f1" sourceRef="s" targetRef="t"/>
    <bpmn:serviceTask id="t" name="invoice">
      <bpmn:extensionElements><zeebe:taskDefinition type="%[1]s" retries="5"/></bpmn:extensionElements>
      <bpmn:outgoing>f2</bpmn:outgoing>
    </bpmn:serviceTask>
    <bpmn:sequenceFlow id="f2" sourceRef="t" targetRef="e"/>
    <bpmn:endEvent id="e"/>
  </bpmn:process>
</bpmn:definitions>`, processID)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if _, err := c.NewDeployResourceCommand().AddResource([]byte(bpmn), processID+".bpmn").Send(ctx); err != nil {
		t.Fatalf("deploy %s: %v", processID, err)
	}
	return processID
}

func liveCreateInvoiceInstance(t *testing.T, c zbc.Client, processID string, job invoiceJob) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	step, err := c.NewCreateInstanceCommand().BPMNProcessId(processID).LatestVersion().
		VariablesFromMap(map[string]any{
			"operation_id": job.OperationID,
			"invoice":      job.Invoice,
			"amount_cents": job.AmountCents,
		})
	if err != nil {
		t.Fatalf("variables for %s: %v", job.OperationID, err)
	}
	if _, err := step.Send(ctx); err != nil {
		t.Fatalf("create instance for %s: %v", job.OperationID, err)
	}
}

// liveActivateInvoice activates up to max jobs of one type for a named
// worker and holds each lock for lock: the lock duration is the witness's
// handle on engine-side job expiry and redelivery.
func liveActivateInvoice(ctx context.Context, c zbc.Client, taskType, name string, max int32, lock time.Duration) ([]entities.Job, error) {
	return c.NewActivateJobsCommand().JobType(taskType).MaxJobsToActivate(max).Timeout(lock).WorkerName(name).Send(ctx)
}

// liveInvoiceJob maps one activated job onto the example's work item.
func liveInvoiceJob(j *entities.Job) (invoiceJob, error) {
	vars, err := j.GetVariablesAsMap()
	if err != nil {
		return invoiceJob{}, err
	}
	id, _ := vars["operation_id"].(string)
	inv, _ := vars["invoice"].(string)
	cents, _ := vars["amount_cents"].(float64)
	return invoiceJob{OperationID: id, Invoice: inv, AmountCents: int(cents)}, nil
}

// liveDeliverInvoice routes one engine job delivery through the example's
// governed flow on its shared stores. A delivery whose OperationID
// already has a recorded run is answered off the run row: the loser gets
// the stored result and the typed OperationExistsError carrying that
// run's id instead of a second governed send, so the invoice executes
// exactly once however often the engine delivers the job.
func liveDeliverInvoice(ctx context.Context, f *flow, job invoiceJob) (string, error) {
	run, err := f.runs.ByOperation(ctx, f.origin.Tenant, job.OperationID)
	switch {
	case err == nil:
		return liveRecordedResult(ctx, f, job), stores.OperationExistsError{RunID: run.RunID}
	case !errors.Is(err, stores.ErrRunNotFound):
		return "", err
	}
	out, err := f.Process(ctx, job)
	if err != nil {
		return "", err
	}
	if !out.executed || out.denied || out.suspended {
		return "", fmt.Errorf("job %s outcome executed=%v denied=%v suspended=%v (%s)", job.OperationID, out.executed, out.denied, out.suspended, out.reason)
	}
	return liveRecordedResult(ctx, f, job), nil
}

// liveRecordedResult reads back what the first delivery stored: the
// invoice.send result the governed path appended to the operation's
// session history. Empty means nothing is recorded; callers refuse to
// complete a job without the stored answer.
func liveRecordedResult(ctx context.Context, f *flow, job invoiceJob) string {
	ctx = types.WithPrincipal(ctx, f.origin)
	hist, err := f.sessions.Load(ctx, "invoice-"+job.OperationID)
	if err != nil {
		return ""
	}
	var res string
	for _, m := range hist.Messages {
		for _, b := range m.Blocks {
			r, ok := b.(types.ToolResult)
			if !ok {
				continue
			}
			if r.Error != nil {
				res = "denied: " + r.Error.Message
				continue
			}
			res = resultText(r)
		}
	}
	return res
}

// liveCompleteInvoice completes one job with the recorded result.
func liveCompleteInvoice(ctx context.Context, c zbc.Client, key int64, result string) error {
	cmd, err := c.NewCompleteJobCommand().JobKey(key).VariablesFromMap(map[string]any{"result": result})
	if err != nil {
		return err
	}
	_, err = cmd.Send(ctx)
	return err
}

func TestCamundaInvoiceLive(t *testing.T) {
	endpoint := os.Getenv("LIVE_CAMUNDA_ENDPOINT")
	if endpoint == "" {
		t.Skipf("LIVE_CAMUNDA_ENDPOINT is not set: provision the broker to run the live zeebe witness")
	}
	c, err := zbc.NewClient(&zbc.ClientConfig{GatewayAddress: endpoint, UsePlaintextConnection: true})
	if err != nil {
		t.Fatalf("zeebe client: %v", err)
	}
	defer func() {
		if cerr := c.Close(); cerr != nil {
			t.Errorf("close zeebe client: %v", cerr)
		}
	}()
	version := os.Getenv("LIVE_CAMUNDA_VERSION")
	if topo := liveZeebeReady(t, c); topo != "" {
		version = topo
	}
	if version == "" {
		t.Fatal("no engine-reported broker version and no LIVE_CAMUNDA_VERSION pin: the witness refuses to record an unversioned run")
	}
	load := startLiveLoad()
	t.Run("performance.live-camunda-invoice-under-load", func(t *testing.T) {
		from := time.Now()
		t.Logf("broker version: %s", version)
		t.Run("engines.redelivery-returns-the-same-result", func(t *testing.T) {
			stamp := time.Now().UnixNano()
			taskType := liveDeployInvoiceProcess(t, c, stamp)
			job := invoiceJob{
				OperationID: fmt.Sprintf("live-inv-redeliver-%d", stamp),
				Invoice:     "INV-LIVE-RED",
				AmountCents: 4200,
			}
			liveCreateInvoiceInstance(t, c, taskType, job)
			f := newFlow(&fakeClock{t: time.Now()})
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			js, err := liveActivateInvoice(ctx, c, taskType, "live-witness-1", 1, 30*time.Second)
			if err != nil {
				t.Fatalf("activate: %v", err)
			}
			if len(js) != 1 {
				t.Fatalf("activated %d jobs, want the one invoice job", len(js))
			}
			jv, err := liveInvoiceJob(&js[0])
			if err != nil {
				t.Fatalf("variables: %v", err)
			}
			if jv.OperationID != job.OperationID {
				t.Fatalf("activated operation %q, want %q", jv.OperationID, job.OperationID)
			}
			first, err := liveDeliverInvoice(ctx, f, jv)
			if err != nil {
				t.Fatalf("first delivery: %v", err)
			}
			if first == "" {
				t.Fatal("first delivery recorded no result to complete the job with")
			}
			winner, err := f.runs.ByOperation(ctx, f.origin.Tenant, job.OperationID)
			if err != nil {
				t.Fatalf("by operation after the first delivery: %v", err)
			}
			if winner.State != stores.Finished {
				t.Fatalf("winner run state %v, want Finished", winner.State)
			}
			if n := len(f.tool.ran()); n != 1 {
				t.Fatalf("first delivery executed the send %d times, want 1", n)
			}
			// The worker dies after processing, before completing: the
			// engine must redeliver the same job.
			if _, err := c.NewFailJobCommand().JobKey(js[0].Key).Retries(js[0].Retries - 1).RetryBackoff(200 * time.Millisecond).ErrorMessage("live witness: worker died after processing").Send(ctx); err != nil {
				t.Fatalf("fail job: %v", err)
			}
			var again *entities.Job
			deadline := time.Now().Add(15 * time.Second)
			for time.Now().Before(deadline) {
				js2, err := liveActivateInvoice(ctx, c, taskType, "live-witness-2", 4, 30*time.Second)
				if err != nil {
					if ctx.Err() != nil {
						break
					}
					t.Fatalf("reactivate: %v", err)
				}
				for i := range js2 {
					if js2[i].Key == js[0].Key {
						again = &js2[i]
					}
				}
				if again != nil {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if again == nil {
				t.Fatal("the failed job was not redelivered within 15s")
			}
			jv2, err := liveInvoiceJob(again)
			if err != nil {
				t.Fatalf("redelivered variables: %v", err)
			}
			if jv2.OperationID != job.OperationID {
				t.Fatalf("redelivered operation %q, want %q", jv2.OperationID, job.OperationID)
			}
			// The redelivered key carries the recorded operation: the run
			// row answers the duplicate with the stored result and the
			// typed refusal, and no second send runs.
			replayed, err := liveDeliverInvoice(ctx, f, jv2)
			exists, ok := errors.AsType[stores.OperationExistsError](err)
			if !ok {
				t.Fatalf("redelivery error %v, want stores.OperationExistsError", err)
			}
			if !errors.Is(err, types.ErrOperationExists) {
				t.Fatalf("redelivery error %v, want errors.Is types.ErrOperationExists", err)
			}
			if exists.RunID != winner.RunID {
				t.Fatalf("redelivery refused with run %q, want the recorded %q", exists.RunID, winner.RunID)
			}
			byOp, err := f.runs.ByOperation(ctx, f.origin.Tenant, job.OperationID)
			if err != nil || byOp.RunID != exists.RunID {
				t.Fatalf("ByOperation run %q (err %v), want the refused run %q", byOp.RunID, err, exists.RunID)
			}
			if replayed != first {
				t.Fatalf("redelivery returned %q, want the stored %q", replayed, first)
			}
			if n := len(f.tool.ran()); n != 1 {
				t.Fatalf("redelivery executed the send %d times, want the recorded 1", n)
			}
			if err := liveCompleteInvoice(ctx, c, again.Key, replayed); err != nil {
				t.Fatalf("complete: %v", err)
			}
		})
		t.Run("engines.duplicate-workers", func(t *testing.T) {
			stamp := time.Now().UnixNano()
			taskType := liveDeployInvoiceProcess(t, c, stamp)
			job := invoiceJob{
				OperationID: fmt.Sprintf("live-inv-dup-%d", stamp),
				Invoice:     "INV-LIVE-DUP",
				AmountCents: 1300,
			}
			liveCreateInvoiceInstance(t, c, taskType, job)
			f := newFlow(&fakeClock{t: time.Now()})
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()

			// Worker A claims the only job of the type under a short lock
			// and drives the governed flow; the effect barrier parks the
			// send after the operation is admitted, so A still holds the
			// active run when the lock expires and the engine requeues
			// the work.
			jsA, err := liveActivateInvoice(ctx, c, taskType, "live-dup-worker-a", 1, time.Second)
			if err != nil {
				t.Fatalf("worker a activate: %v", err)
			}
			if len(jsA) != 1 {
				t.Fatalf("worker a activated %d jobs, want the one invoice job", len(jsA))
			}
			jvA, err := liveInvoiceJob(&jsA[0])
			if err != nil {
				t.Fatalf("worker a variables: %v", err)
			}
			if jvA.OperationID != job.OperationID {
				t.Fatalf("worker a activated operation %q, want %q", jvA.OperationID, job.OperationID)
			}
			release := make(chan struct{})
			f.tool.holdEffects(release)
			aDone := make(chan struct {
				first string
				err   error
			}, 1)
			go func() {
				first, err := liveDeliverInvoice(ctx, f, jvA)
				aDone <- struct {
					first string
					err   error
				}{first: first, err: err}
			}()

			// The barrier parks the send after the operation is admitted:
			// wait for the active run row before the lock expires.
			var winner stores.Run
			admitBy := time.Now().Add(30 * time.Second)
			for {
				winner, err = f.runs.ByOperation(ctx, f.origin.Tenant, job.OperationID)
				if !errors.Is(err, stores.ErrRunNotFound) {
					break
				}
				if time.Now().After(admitBy) || ctx.Err() != nil {
					t.Fatal("worker a never admitted the operation within 30s")
				}
				time.Sleep(50 * time.Millisecond)
			}
			if err != nil {
				t.Fatalf("by operation while worker a parks: %v", err)
			}
			if n := len(f.tool.ran()); n != 0 {
				t.Fatalf("worker a executed the send %d times behind the barrier, want 0", n)
			}

			// Worker B polls the same type until the expired lock hands it
			// the same job key: two workers really held one operation.
			var again *entities.Job
			deadline := time.Now().Add(30 * time.Second)
			for time.Now().Before(deadline) {
				jsB, err := liveActivateInvoice(ctx, c, taskType, "live-dup-worker-b", 1, time.Second)
				if err != nil {
					if ctx.Err() != nil {
						break
					}
					continue
				}
				if len(jsB) > 0 {
					again = &jsB[0]
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if again == nil {
				t.Fatal("the expired lock did not requeue the job within 30s")
			}
			if again.Key != jsA[0].Key {
				t.Fatalf("worker b got job %d, want the key %d worker a held", again.Key, jsA[0].Key)
			}
			jvB, err := liveInvoiceJob(again)
			if err != nil {
				t.Fatalf("worker b variables: %v", err)
			}

			// Worker B claims the expired job while worker a is still
			// parked inside the effect. A second admission of the same
			// operation is refused off the active run row: the loser
			// carries the winner's run id and nothing has executed yet.
			_, _, err = startWorkerRun(types.WithPrincipal(ctx, f.origin), f.runs, jvB, "live-dup-worker-b")
			exists, ok := errors.AsType[stores.OperationExistsError](err)
			if !ok {
				t.Fatalf("worker b admission error %v, want stores.OperationExistsError", err)
			}
			if !errors.Is(err, types.ErrOperationExists) {
				t.Fatalf("worker b admission error %v, want errors.Is types.ErrOperationExists", err)
			}
			if exists.RunID != winner.RunID {
				t.Fatalf("worker b admission refused with run %q, want the active %q", exists.RunID, winner.RunID)
			}

			// The governed duplicate is refused the same way, with no
			// result recorded while the send is parked.
			recorded, err := liveDeliverInvoice(ctx, f, jvB)
			exists, ok = errors.AsType[stores.OperationExistsError](err)
			if !ok {
				t.Fatalf("worker b error %v, want stores.OperationExistsError", err)
			}
			if !errors.Is(err, types.ErrOperationExists) {
				t.Fatalf("worker b error %v, want errors.Is types.ErrOperationExists", err)
			}
			if exists.RunID != winner.RunID {
				t.Fatalf("worker b refused with run %q, want the active %q", exists.RunID, winner.RunID)
			}
			if recorded != "" {
				t.Fatalf("worker b got %q off an active run, want nothing recorded yet", recorded)
			}

			// Release the barrier: worker a finishes the send exactly
			// once, and worker b then answers the job off the persisted
			// result instead of a second send.
			close(release)
			aRes := <-aDone
			if aRes.err != nil {
				t.Fatalf("worker a delivery: %v", aRes.err)
			}
			first := aRes.first
			if first == "" {
				t.Fatal("worker a recorded no result")
			}
			winner, err = f.runs.ByOperation(ctx, f.origin.Tenant, job.OperationID)
			if err != nil {
				t.Fatalf("by operation after worker a: %v", err)
			}
			if winner.State != stores.Finished {
				t.Fatalf("winner run state %v, want Finished", winner.State)
			}
			replayed, err := liveDeliverInvoice(ctx, f, jvB)
			exists, ok = errors.AsType[stores.OperationExistsError](err)
			if !ok {
				t.Fatalf("worker b retry error %v, want stores.OperationExistsError", err)
			}
			if !errors.Is(err, types.ErrOperationExists) {
				t.Fatalf("worker b retry error %v, want errors.Is types.ErrOperationExists", err)
			}
			if exists.RunID != winner.RunID {
				t.Fatalf("worker b refused with run %q, want the recorded %q", exists.RunID, winner.RunID)
			}
			if replayed != first {
				t.Fatalf("worker b returned %q, want the stored %q", replayed, first)
			}
			if n := len(f.tool.ran()); n != 1 {
				t.Fatalf("two workers executed the send %d times, want exactly 1", n)
			}
			if err := liveCompleteInvoice(ctx, c, again.Key, replayed); err != nil {
				t.Fatalf("worker b complete: %v", err)
			}
		})
		load.cancel()
		load.assertOverlap(t, from)
	})
}
