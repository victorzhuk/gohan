// live_test.go witnesses the kafka-refunds composition against a real
// Kafka broker: the broker redelivers the same message, the governed
// consumer answers with the recorded result instead of refunding twice,
// and a crash between the recorded approval and the resumed drive is
// completed by recovery exactly once while the delivery stays real. The
// bounded storm from testkit/loadtest runs in the background while the
// witness drives the engine. Provisioning sets LIVE_KAFKA_BROKER and
// records LIVE_KAFKA_VERSION; without the broker the witness skips, and
// a skipped witness never counts as a pass.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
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
	entry, created, err := st.Journal.Reserve(ctx, key, "storm.tool", std.CanonicalFingerprint("storm.tool", args), args)
	if err != nil {
		return err
	}
	_ = entry
	if !created {
		return nil
	}
	return st.Journal.Complete(ctx, key, types.ToolResult{ID: key.CallID, Outcome: types.Succeeded})
}

// assertOverlap proves the storm is nonzero, bounded, and overlapped the
// live window: every worker ran at least one round between from and the
// cancellation, and exactly the injected journal outage fired.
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

// liveKafkaReady waits for the broker to answer metadata, so a witness
// fails its own case and not the broker's startup race.
func liveKafkaReady(t *testing.T, broker string) {
	t.Helper()
	deadline := time.Now().Add(60 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		conn, err := kafka.Dial("tcp", broker)
		if err == nil {
			_, lastErr = conn.ReadPartitions()
			_ = conn.Close()
			if lastErr == nil {
				return
			}
		} else {
			lastErr = err
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("kafka broker %s not ready within 60s: %v", broker, lastErr)
}

// liveKafkaTopic creates a one-partition topic unique to this run, so the
// two cases hold their own offsets and groups without interference.
func liveKafkaTopic(t *testing.T, broker, kind string) string {
	t.Helper()
	name := fmt.Sprintf("gohan-live-%s-%d", kind, time.Now().UnixNano())
	client := &kafka.Client{Addr: kafka.TCP(broker), Timeout: 5 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := client.CreateTopics(ctx, &kafka.CreateTopicsRequest{
		Topics: []kafka.TopicConfig{{Topic: name, NumPartitions: 1, ReplicationFactor: 1}},
	}); err != nil {
		t.Fatalf("create topic %s: %v", name, err)
	}
	return name
}

func liveKafkaDrop(t *testing.T, broker, topic string) {
	t.Helper()
	client := &kafka.Client{Addr: kafka.TCP(broker), Timeout: 5 * time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := client.DeleteTopics(ctx, &kafka.DeleteTopicsRequest{Topics: []string{topic}}); err != nil {
		t.Logf("drop topic %s: %v", topic, err)
	}
}

func liveKafkaProduce(t *testing.T, broker, topic string, ev RefundEvent) {
	t.Helper()
	val, err := json.Marshal(map[string]any{"order_id": ev.OrderID, "amount_cents": ev.Cents})
	if err != nil {
		t.Fatalf("produce value: %v", err)
	}
	w := &kafka.Writer{Addr: kafka.TCP(broker), Topic: topic, AllowAutoTopicCreation: false}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := w.WriteMessages(ctx, kafka.Message{Key: []byte(ev.Key), Value: val}); err != nil {
		t.Fatalf("produce to %s: %v", topic, err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("produce close: %v", err)
	}
}

func liveKafkaReader(t *testing.T, broker, topic, group string) *kafka.Reader {
	t.Helper()
	return kafka.NewReader(kafka.ReaderConfig{
		Brokers:     []string{broker},
		GroupID:     group,
		Topic:       topic,
		MinBytes:    1,
		MaxBytes:    1e6,
		MaxWait:     200 * time.Millisecond,
		StartOffset: kafka.FirstOffset,
	})
}

// liveKafkaConsume polls the reader until the wanted key arrives, runs
// the example's consumer handle on it, and commits only when commit says
// so: at-least-once delivery, the commit after the work.
func liveKafkaConsume(ctx context.Context, t *testing.T, r *kafka.Reader, d *deliverer, want string, commit bool) (string, error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		mctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		msg, err := r.FetchMessage(mctx)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				continue
			}
			t.Fatalf("fetch: %v", err)
		}
		var payload struct {
			OrderID     string `json:"order_id"`
			AmountCents int    `json:"amount_cents"`
		}
		if err := json.Unmarshal(msg.Value, &payload); err != nil {
			t.Fatalf("message value %s: %v", msg.Value, err)
		}
		ev := RefundEvent{Key: string(msg.Key), OrderID: payload.OrderID, Cents: payload.AmountCents}
		hctx, hcancel := context.WithTimeout(ctx, 30*time.Second)
		res, err := d.c.handle(hctx, ev)
		hcancel()
		if commit {
			cctx, ccancel := context.WithTimeout(ctx, 10*time.Second)
			if cerr := r.CommitMessages(cctx, msg); cerr != nil {
				ccancel()
				t.Fatalf("commit: %v", cerr)
			}
			ccancel()
		}
		if ev.Key == want {
			return res, err
		}
	}
	t.Fatalf("no message with key %s within 30s", want)
	return "", nil
}

// liveKafkaFetch polls the reader until the wanted key arrives and
// returns the message uncommitted: the commit stays with the work.
func liveKafkaFetch(ctx context.Context, t *testing.T, r *kafka.Reader, want string) kafka.Message {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		fctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		msg, err := r.FetchMessage(fctx)
		cancel()
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				continue
			}
			t.Fatalf("fetch: %v", err)
		}
		if string(msg.Key) == want {
			return msg
		}
	}
	t.Fatalf("no message with key %s within 30s", want)
	return kafka.Message{}
}

// liveResumeWitness counts the fenced resume leases recovery takes, so
// the crash case proves the Resuming transition ran exactly once.
type liveResumeWitness struct {
	*stores.MemoryRuns
	resuming atomic.Int64
}

func (w *liveResumeWitness) ResumingCheckpoint(ctx context.Context, runID string, t types.ResumeToken, ttl time.Duration) (stores.Lease, error) {
	w.resuming.Add(1)
	return w.MemoryRuns.ResumingCheckpoint(ctx, runID, t, ttl)
}

// liveCrashPolicy resolves the approval policy the ask parks under.
type liveCrashPolicy struct{}

func (liveCrashPolicy) ApprovalPolicy(context.Context, types.RiskTier, string, bool) (permission.ApprovalPolicy, error) {
	return permission.ApprovalPolicy{Scope: "approve:tool", Quorum: 1}, nil
}

// liveCrashFlow is the governed refunds flow the crash case drives: the
// example's wiring with the checkpoint store the approval ask parks
// through, a runs witness on the resume leases, and the shared refund
// side effect the test counts across the crash.
type liveCrashFlow struct {
	stack   *gohan.Stack
	conv    gohan.Conversation
	runs    *liveResumeWitness
	cps     *stores.MemoryCheckpoints
	journal *stores.MemoryJournal
	asks    atomic.Int64
	current RefundEvent
}

func newLiveCrashFlow(t *testing.T, d *deliverer) *liveCrashFlow {
	t.Helper()
	runs := &liveResumeWitness{MemoryRuns: stores.NewMemoryRuns(stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
		p, ok := types.PrincipalFrom(ctx)
		if !ok {
			return types.RunInfo{}, false
		}
		return types.RunInfo{Principal: p}, true
	}))}
	f := &liveCrashFlow{
		runs: runs,
		// Recovery discovery consults the run store for the current
		// suspension token and the fenced resume lease. An unbound
		// checkpoint store refuses the sweep instead of guessing.
		cps: stores.NewMemoryCheckpoints(
			stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom),
			stores.WithMemoryCheckpointRuns(runs),
		),
		journal: stores.NewMemoryJournal(),
	}
	stack, err := gohan.Build(append(std.Defaults(),
		gohan.WithStores(stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Journal:     f.journal,
			Runs:        f.runs,
			Checkpoints: f.cps,
		}),
		gohan.WithModels(&refundScript{}),
		gohan.WithLimitBaseline(types.BatchLimits),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "refunds"},
			Profile: "scripted",
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: slices.Clone(in.History)}, nil
			},
			Tools: []types.Tool{refundCall{do: d.settle}},
			ToolChain: chains.ToolChain{{
				Name: "journal",
				Kind: chains.KindJournal,
				Use: std.Journal(f.journal,
					std.WithJournalSpecs(refundSpecLookup),
					std.WithJournalSessionID(deliverySession(func() RefundEvent { return f.current })),
				),
			}},
			Decider: liveCrashDecider{f: f},
		}),
	)...)
	if err != nil {
		t.Fatalf("crash flow: %v", err)
	}
	conv, err := gohan.NewNativeConversation(stack, "refunds",
		gohan.WithConversationRuns(f.runs),
		gohan.WithConversationCheckpoints(f.cps),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
		gohan.WithConversationApprovalPolicy(liveCrashPolicy{}),
	)
	if err != nil {
		t.Fatalf("crash conversation: %v", err)
	}
	f.stack = stack
	f.conv = conv
	return f
}

// suspend delivers one message through the governed flow and returns the
// token the approval ask parked.
func (f *liveCrashFlow) suspend(t *testing.T, ev RefundEvent) types.ResumeToken {
	t.Helper()
	ctx := types.WithPrincipal(t.Context(), types.Principal{
		Tenant:  ev.Tenant(),
		Subject: "refunds-worker",
	})
	ctx = types.WithIdempotencyKey(ctx, ev.Key)
	f.current = ev
	var token types.ResumeToken
	for event, err := range f.conv.Send(ctx, ev.SessionID(), types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: ev.request()}},
	}) {
		if err != nil {
			t.Fatalf("send into the ask: %v", err)
		}
		if s, ok := event.(types.Suspended); ok {
			token = s.Token
		}
	}
	if token == "" {
		t.Fatal("the delivery did not suspend for approval")
	}
	return token
}

// liveCrashDecider asks for the operator's approval on the first consult
// and allows every consult after it: the recorded decision drives the
// recovered refund without a second ask.
type liveCrashDecider struct{ f *liveCrashFlow }

func (d liveCrashDecider) Decide(context.Context, *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	if d.f.asks.Add(1) == 1 {
		return types.Decision[permission.Verdict]{Value: permission.Ask, Confidence: 1}, nil
	}
	return types.Decision[permission.Verdict]{Value: permission.Allow, Confidence: 1}, nil
}

func TestKafkaRefundsLive(t *testing.T) {
	broker := os.Getenv("LIVE_KAFKA_BROKER")
	if broker == "" {
		t.Skipf("LIVE_KAFKA_BROKER is not set: provision the broker to run the live kafka witness")
	}
	version := os.Getenv("LIVE_KAFKA_VERSION")
	if version == "" || version == "unknown" {
		t.Fatalf("LIVE_KAFKA_VERSION is %q: provisioning must record the broker version before the witness runs", version)
	}
	liveKafkaReady(t, broker)
	d, err := newOfflineDeliverer(func() bool { return false })
	if err != nil {
		t.Fatalf("consumer: %v", err)
	}
	load := startLiveLoad()
	t.Run("performance.live-kafka-refunds-under-load", func(t *testing.T) {
		from := time.Now()
		t.Logf("broker version: %s", version)
		t.Run("engines.redelivery-returns-the-same-result", func(t *testing.T) {
			topic := liveKafkaTopic(t, broker, "redelivery")
			t.Cleanup(func() { liveKafkaDrop(t, broker, topic) })
			ev := RefundEvent{Key: "live-ord-redeliver", OrderID: "live-ord-redeliver", Cents: 2500}
			liveKafkaProduce(t, broker, topic, ev)
			r := liveKafkaReader(t, broker, topic, topic)
			defer func() {
				if cerr := r.Close(); cerr != nil {
					t.Errorf("close kafka reader: %v", cerr)
				}
			}()
			first, err := liveKafkaConsume(context.Background(), t, r, d, ev.Key, true)
			if err != nil {
				t.Fatalf("first delivery: %v", err)
			}
			if first == "" {
				t.Fatal("first delivery recorded no result")
			}
			if n := d.executes(ev.OrderID); n != 1 {
				t.Fatalf("first delivery executed the refund %d times, want 1", n)
			}
			liveKafkaProduce(t, broker, topic, ev)
			again, err := liveKafkaConsume(context.Background(), t, r, d, ev.Key, true)
			redelivered, ok := asRedelivered(err)
			if !ok {
				t.Fatalf("redelivery error %v, want ErrRedelivered", err)
			}
			run, rerr := d.c.runs.ByOperation(context.Background(), ev.Tenant(), ev.Key)
			if rerr != nil {
				t.Fatalf("recorded run: %v", rerr)
			}
			if redelivered.RunID != run.RunID {
				t.Fatalf("redelivery run id %q, want the recorded %q", redelivered.RunID, run.RunID)
			}
			if redelivered.Result != first || again != first {
				t.Fatalf("redelivery replayed %q and %q, want the recorded %q", redelivered.Result, again, first)
			}
			if n := d.executes(ev.OrderID); n != 1 {
				t.Fatalf("redelivery executed the refund %d times, want 1", n)
			}
		})
		t.Run("engines.crash-after-consume", func(t *testing.T) {
			topic := liveKafkaTopic(t, broker, "crash")
			t.Cleanup(func() { liveKafkaDrop(t, broker, topic) })
			ev := RefundEvent{Key: "live-ord-crash", OrderID: "live-ord-crash", Cents: 900}
			liveKafkaProduce(t, broker, topic, ev)
			f := newLiveCrashFlow(t, d)
			// The first process fetches the delivery and drives it into
			// the approval ask. The message stays uncommitted and the
			// reader leaves the group: the process dies here.
			r := liveKafkaReader(t, broker, topic, topic)
			crash := sync.OnceFunc(func() { _ = r.Close() })
			t.Cleanup(crash)
			msg := liveKafkaFetch(t.Context(), t, r, ev.Key)
			var payload struct {
				OrderID     string `json:"order_id"`
				AmountCents int    `json:"amount_cents"`
			}
			if err := json.Unmarshal(msg.Value, &payload); err != nil {
				t.Fatalf("message value %s: %v", msg.Value, err)
			}
			delivered := RefundEvent{Key: string(msg.Key), OrderID: payload.OrderID, Cents: payload.AmountCents}
			token := f.suspend(t, delivered)
			run, err := f.runs.ByOperation(t.Context(), delivered.Tenant(), delivered.Key)
			if err != nil {
				t.Fatalf("suspended run: %v", err)
			}
			if run.State != stores.Suspended {
				t.Fatalf("run state after the ask = %v, want Suspended", run.State)
			}
			cp, _, err := f.cps.PendingInput(t.Context(), run.RunID)
			if err != nil {
				t.Fatalf("pending input: %v", err)
			}
			if cp.Reason != types.HumanApproval {
				t.Fatalf("checkpoint reason = %v, want HumanApproval", cp.Reason)
			}
			if cp.RunID != run.RunID {
				t.Fatalf("checkpoint run id = %q, want the suspended %q", cp.RunID, run.RunID)
			}
			crash()
			// The operator records the approval on the pending input and
			// dies again before the resume drive: the decision is
			// durable, the resume lease never landed.
			approved := stores.ResumeInput{
				Verdict: stores.VerdictApprove,
				Approver: &types.Principal{
					Tenant:  ev.Tenant(),
					Subject: "ops-oncall",
				},
			}
			if _, err := f.cps.Consume(t.Context(), token, approved); err != nil {
				t.Fatalf("record the approval: %v", err)
			}
			// The durable checkpoint input is the approval the operator
			// recorded, not a wake that only looks like one: recovery
			// completes a decided input and re-asks an undecided one.
			_, durable, err := f.cps.PendingInput(t.Context(), run.RunID)
			if err != nil {
				t.Fatalf("durable checkpoint input: %v", err)
			}
			if !reflect.DeepEqual(durable, approved) {
				t.Fatalf("durable checkpoint input = %+v, want the approved %+v", durable, approved)
			}
			// Nothing ran before the recovery: the ask parked the call,
			// so the refund side effect never happened.
			if n := d.executes(ev.OrderID); n != 0 {
				t.Fatalf("refund executed %d times before the recovery, want 0", n)
			}
			// The restarted worker rejoins the same group: the broker
			// redelivers the uncommitted message, and recovery completes
			// the recorded decision exactly once.
			r2 := liveKafkaReader(t, broker, topic, topic)
			t.Cleanup(func() { _ = r2.Close() })
			redelivered := liveKafkaFetch(t.Context(), t, r2, ev.Key)
			if redelivered.Topic != msg.Topic {
				t.Fatalf("redelivered topic = %q, want the fetched %q", redelivered.Topic, msg.Topic)
			}
			if redelivered.Partition != msg.Partition {
				t.Fatalf("redelivered partition = %d, want the fetched %d", redelivered.Partition, msg.Partition)
			}
			if redelivered.Offset != msg.Offset {
				t.Fatalf("redelivered offset = %d, want the fetched %d", redelivered.Offset, msg.Offset)
			}
			if err := f.stack.Recover(t.Context(), 10); err != nil {
				t.Fatalf("recover: %v", err)
			}
			cctx, ccancel := context.WithTimeout(t.Context(), 10*time.Second)
			if err := r2.CommitMessages(cctx, redelivered); err != nil {
				ccancel()
				t.Fatalf("commit after recovery: %v", err)
			}
			ccancel()
			fin, err := f.runs.ByOperation(t.Context(), ev.Tenant(), ev.Key)
			if err != nil {
				t.Fatalf("recovered run: %v", err)
			}
			if fin.State != stores.Finished {
				t.Fatalf("recovered run state = %v, want Finished", fin.State)
			}
			if fin.RunID != run.RunID {
				t.Fatalf("recovered run id = %q, want the suspended %q", fin.RunID, run.RunID)
			}
			res, err := replayedResult(f.journal, ev)
			if err != nil || res == "" {
				t.Fatalf("recovered refund journaled %q err %v, want the recorded result", res, err)
			}
			if n := f.runs.resuming.Load(); n != 1 {
				t.Fatalf("fenced resume leases = %d, want exactly 1", n)
			}
			if n := d.executes(ev.OrderID); n != 1 {
				t.Fatalf("recovered refund executed %d times, want 1", n)
			}
			// A second sweep reclaims nothing: the run is terminal.
			if err := f.stack.Recover(t.Context(), 10); err != nil {
				t.Fatalf("second recover: %v", err)
			}
			if n := f.runs.resuming.Load(); n != 1 {
				t.Fatalf("fenced resume leases after the second sweep = %d, want exactly 1", n)
			}
			if n := d.executes(ev.OrderID); n != 1 {
				t.Fatalf("refund executed %d times after the second sweep, want 1", n)
			}
		})
		load.cancel()
		load.assertOverlap(t, from)
	})
}
