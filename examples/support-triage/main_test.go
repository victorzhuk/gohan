package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	stdperm "github.com/victorzhuk/gohan/std/permission"
	stdtaint "github.com/victorzhuk/gohan/std/taint"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

// newConversation builds the governed native conversation over the stack.
func newConversation(t *testing.T, stack *gohan.Stack) gohan.Conversation {
	t.Helper()
	conv, err := gohan.NewNativeConversation(stack, "support_triage",
		gohan.WithConversationRuns(stores.NewMemoryRuns()),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
	)
	if err != nil {
		t.Fatalf("NewNativeConversation: %v", err)
	}
	return conv
}

func sendAll(ctx context.Context, conv gohan.Conversation, session string, msg types.Message) error {
	for _, err := range conv.Send(ctx, session, msg) {
		if err != nil {
			return err
		}
	}
	return nil
}

// toolSpec reads one fixture tool's spec out of the stack's tool list, so
// the assertions judge exactly what a run would see.
func toolSpec(t *testing.T, tools []types.Tool, name string) types.ToolSpec {
	t.Helper()
	for _, tool := range tools {
		if tool.Spec().Name == name {
			return tool.Spec()
		}
	}
	t.Fatalf("tool %q not registered", name)
	return types.ToolSpec{}
}

// fakeTool reads one fixture tool double out of the stack's tool list, so
// the assertions can count the effects a run executed.
func fakeTool(t *testing.T, tools []types.Tool, name string) *gohantest.FakeTool {
	t.Helper()
	tool := toolSpec(t, tools, name)
	_ = tool
	for _, candidate := range tools {
		if candidate.Spec().Name == name {
			fake, ok := candidate.(*gohantest.FakeTool)
			if !ok {
				t.Fatalf("tool %q is %T, want a *gohantest.FakeTool", name, candidate)
			}
			return fake
		}
	}
	t.Fatalf("tool %q not registered", name)
	return nil
}

func blockText(history []types.Message) string {
	var b strings.Builder
	for _, m := range history {
		for _, blk := range m.Blocks {
			if tx, ok := blk.(types.Text); ok {
				b.WriteString(tx.Text)
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

func TestSupportTriageOffline(t *testing.T) {
	t.Run("pipeline-classify-route-extract-draft", func(t *testing.T) {
		var requests []types.ModelRequest
		model := pipelineModel()
		stack, _, _, _, err := buildStack(&requests, withModel(model))
		if err != nil {
			t.Fatalf("buildStack: %v", err)
		}
		ctx := types.WithPrincipal(context.Background(), triagePrincipal())
		out, err := composePipeline(stack, "").Invoke(ctx, ticketDocument("refund"))
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if out.Label != "refund" {
			t.Fatalf("label = %q, want refund", out.Label)
		}
		if out.Entities.OrderID != "A-1001" || out.Entities.AmountCents != 4990 {
			t.Fatalf("entities = %+v, want order A-1001 at 4990 cents", out.Entities)
		}
		if out.Reply.Subject == "" || out.Reply.Body == "" {
			t.Fatalf("reply = %+v, want subject and body drafted", out.Reply)
		}
		if model.i != 4 {
			t.Fatalf("scripted turns = %d, want 4 (classify, entities, draft, judge)", model.i)
		}

		var retryRequests []types.ModelRequest
		retryModel := refineRetryModel()
		retryStack, _, _, _, err := buildStack(&retryRequests, withModel(retryModel))
		if err != nil {
			t.Fatalf("buildStack retry: %v", err)
		}
		retry, err := composePipeline(retryStack, "").Invoke(ctx, ticketDocument("refund"))
		if err != nil {
			t.Fatalf("retry Invoke: %v", err)
		}
		if retryModel.i != 6 {
			t.Fatalf("retry scripted turns = %d, want 6 (classify, entities, draft, judge below threshold, re-draft, judge accepted)", retryModel.i)
		}
		if retry.Reply.Subject != "Refund approved for order A-1001 (revised)" {
			t.Fatalf("accepted reply subject = %q, want the re-drafted one", retry.Reply.Subject)
		}
	})

	t.Run("refund-dispute-procedure", func(t *testing.T) {
		var requests []types.ModelRequest
		stack, _, tools, skillSet, err := buildStack(&requests, withModel(skillsRunModel()))
		if err != nil {
			t.Fatalf("buildStack: %v", err)
		}
		hasher, ok := skillSet.(interface{ SkillHashes() map[string]string })
		if !ok {
			t.Fatalf("skills registration exposes no SkillHashes")
		}
		if hashes := hasher.SkillHashes(); hashes["refund_dispute_procedure"] == "" {
			t.Fatalf("catalog hashes = %v, want refund_dispute_procedure pinned", hashes)
		}
		conv := newConversation(t, stack)
		ctx := types.WithPrincipal(context.Background(), triagePrincipal())
		if err := sendAll(ctx, conv, "skills-run", types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "Ticket T-9: duplicate charge dispute."}},
		}); err != nil {
			t.Fatalf("send: %v", err)
		}
		if len(requests) == 0 {
			t.Fatalf("no assembled request recorded")
		}
		if !strings.Contains(blockText(requests[len(requests)-1].Messages), "refund_dispute_procedure") {
			t.Fatalf("assembled request carries no refund_dispute_procedure catalog entry")
		}
		if got := toolSpec(t, tools, "load_skill").Effect; got != types.ReadOnly {
			t.Fatalf("load_skill effect = %v, want ReadOnly", got)
		}
		refund := toolSpec(t, tools, "refund_ticket")
		if refund.Effect != types.SideEffect {
			t.Fatalf("refund_ticket effect = %v, want SideEffect", refund.Effect)
		}
		d := permission.DecideCall(ctx, nil, &permission.ToolInvocation{Spec: refund})
		if d.Verdict != permission.Ask {
			t.Fatalf("gate verdict for refund_ticket = %v, want Ask", d.Verdict)
		}
	})

	t.Run("taint-customer-data-to-email", func(t *testing.T) {
		var requests []types.ModelRequest
		_, _, tools, _, err := buildStack(&requests)
		if err != nil {
			t.Fatalf("buildStack: %v", err)
		}
		hook, err := stdtaint.New(stdtaint.TaintPolicy{
			ToExfil:      types.TaintDeny,
			ToSideEffect: types.TaintAsk,
			ToReadOnly:   types.TaintAllow,
			MinMatch:     16,
		}, nil)
		if err != nil {
			t.Fatalf("taint policy: %v", err)
		}
		email := toolSpec(t, tools, "send_email")
		inv := &permission.ToolInvocation{
			Spec: email,
			Call: types.ToolUse{ID: "call_email", Name: "send_email", Args: emailArgs()},
		}
		allow := policyDecider{"send_email": permission.Allow}
		tainted := permission.DecideCall(
			types.WithTaintWindow(context.Background(), []types.Block{customerLookupResult()}),
			allow, inv, permission.WithTaintHook(hook),
		)
		if tainted.Verdict != permission.TaintDenied {
			t.Fatalf("verdict with tainted window = %v, want TaintDenied", tainted.Verdict)
		}
		if len(tainted.Taints) != 1 || tainted.Taints[0].Arg != "to" || tainted.Taints[0].Match != "vip-88410@example.test" {
			t.Fatalf("taints = %+v, want the to argument matched on the customer address", tainted.Taints)
		}
		clean := permission.DecideCall(
			types.WithTaintWindow(context.Background(), []types.Block{types.Text{Text: "ticket text without the customer record"}}),
			allow, inv, permission.WithTaintHook(hook),
		)
		if clean.Verdict != permission.Allow {
			t.Fatalf("verdict without the tainted block = %v, want Allow", clean.Verdict)
		}
	})

	t.Run("journal-fingerprint-idempotent-consumption", func(t *testing.T) {
		ctx := context.Background()
		var requests []types.ModelRequest
		stack, storeStack, tools, _, err := buildStack(&requests, withModel(refundDeliveryModel()), withJournalTool())
		if err != nil {
			t.Fatalf("buildStack: %v", err)
		}
		refund := fakeTool(t, tools, refundToolName)
		conv := newConversation(t, stack)
		deliverer := newTopicDeliverer(conv, storeStack.Journal)
		ticket := refundTicket{Ticket: "T-1001", Order: "A-1001", Cents: 4990}
		args, err := json.Marshal(ticket)
		if err != nil {
			t.Fatalf("marshal ticket: %v", err)
		}
		fp := std.CanonicalFingerprint(refundToolName, args)
		if ran := refund.Calls(); len(ran) != 0 {
			t.Fatalf("refund executions before any delivery = %d, want 0", len(ran))
		}
		first, replayed, err := deliverer.deliver(ctx, "topic-ticket-1001", ticket)
		if err != nil || replayed {
			t.Fatalf("first delivery: replayed=%v err=%v", replayed, err)
		}
		if deliverer.asks != 1 {
			t.Fatalf("resolved refund asks = %d, want the one human-approval ask", deliverer.asks)
		}
		if ran := refund.Calls(); len(ran) != 1 {
			t.Fatalf("refund executions = %d, want 1 after the approved delivery", len(ran))
		}
		second, replayed, err := deliverer.deliver(ctx, "topic-ticket-1001", ticket)
		if err != nil || !replayed {
			t.Fatalf("redelivery: replayed=%v err=%v, want a replay", replayed, err)
		}
		if deliverer.asks != 1 {
			t.Fatalf("resolved refund asks = %d after the redelivery, want 1", deliverer.asks)
		}
		if ran := refund.Calls(); len(ran) != 1 {
			t.Fatalf("refund executions = %d, want 1 after the redelivery", len(ran))
		}
		firstText := blockText([]types.Message{{Blocks: first.Content}})
		secondText := blockText([]types.Message{{Blocks: second.Content}})
		if firstText != secondText || !strings.Contains(firstText, "refund executed") {
			t.Fatalf("replayed result %q differs from recorded %q", secondText, firstText)
		}
		entries, err := deliverer.journal.ByFingerprint(ctx, "topic-ticket-1001", fp)
		if err != nil {
			t.Fatalf("ByFingerprint: %v", err)
		}
		if len(entries) != 1 || entries[0].State != stores.Completed {
			t.Fatalf("entries = %+v, want exactly one completed entry", entries)
		}
	})

	t.Run("confidence-escalation", func(t *testing.T) {
		ctx := context.Background()
		var requests []types.ModelRequest
		_, _, tools, _, err := buildStack(&requests)
		if err != nil {
			t.Fatalf("buildStack: %v", err)
		}
		inv := &permission.ToolInvocation{Spec: toolSpec(t, tools, "lookup_ticket")}
		low := constDecider{v: permission.Allow, c: 0.4}
		if got := permission.DecideCall(ctx, low, inv, permission.MinConfidence(0.9)); got.Verdict != permission.Ask {
			t.Fatalf("verdict at confidence 0.4 = %v, want Ask", got.Verdict)
		}
		high := constDecider{v: permission.Allow, c: 0.95}
		if got := permission.DecideCall(ctx, high, inv, permission.MinConfidence(0.9)); got.Verdict != permission.Allow {
			t.Fatalf("verdict at confidence 0.95 = %v, want Allow", got.Verdict)
		}
	})

	t.Run("batch-admission-versus-interactive", func(t *testing.T) {
		ctx := types.WithPrincipal(context.Background(), triagePrincipal())
		msg := types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "Triage tickets T-1, T-2 and T-3."}}}

		// The batch admission class: types.BatchLimits narrowed below the
		// three-call scripted turn refuses the batch and executes nothing.
		batch := types.BatchLimits
		batch.MaxTurns = 4
		batch.MaxToolCalls = 2
		var refusedRequests []types.ModelRequest
		refusedModel := batchModel()
		refusedStack, _, refusedTools, _, err := buildStack(&refusedRequests, withModel(refusedModel), withLimits(batch))
		if err != nil {
			t.Fatalf("buildStack batch: %v", err)
		}
		sendErr := sendAll(ctx, newConversation(t, refusedStack), "batch-narrow", msg)
		if !errors.Is(sendErr, types.ErrBatchOverrun) {
			t.Fatalf("batch run err = %v, want the typed MaxToolCalls batch refusal", sendErr)
		}
		if ran := fakeTool(t, refusedTools, "lookup_ticket").Calls(); len(ran) != 0 {
			t.Fatalf("refused batch executed %v, want zero tool calls", ran)
		}

		// The interactive admission class: types.InteractiveLimits admits
		// the same three-call batch, and the lookups execute.
		var admittedRequests []types.ModelRequest
		admittedModel := batchModel()
		admittedStack, _, admittedTools, _, err := buildStack(&admittedRequests, withModel(admittedModel), withLimits(types.InteractiveLimits))
		if err != nil {
			t.Fatalf("buildStack interactive: %v", err)
		}
		if err := sendAll(ctx, newConversation(t, admittedStack), "batch-wide", msg); err != nil {
			t.Fatalf("interactive run: %v", err)
		}
		if admittedModel.i != 2 {
			t.Fatalf("scripted turns = %d, want 2 after the admitted batch", admittedModel.i)
		}
		if ran := fakeTool(t, admittedTools, "lookup_ticket").Calls(); len(ran) != 3 {
			t.Fatalf("admitted batch executed %d lookups, want 3", len(ran))
		}
	})

	t.Run("approval-expiry-and-pending-cap", func(t *testing.T) {
		waker := newRecordingWaker()
		queue := stdperm.NewExpiryQueue(waker)
		deadline := time.Now().Add(-time.Minute)
		queue.Track("approval-1", permission.ApprovalRequest{
			Risk:      types.RiskMedium,
			ExpiresAt: deadline,
			OnExpiry:  permission.RejectOnExpiry,
		}, permission.ApprovalPolicy{})
		verdict, _, ok := queue.Expire("approval-1")
		if !ok || verdict != stdperm.Reject {
			t.Fatalf("expiry verdict = %v ok=%v, want Reject", verdict, ok)
		}
		if got := waker.scheduled["approval-1"]; !got.Equal(deadline) {
			t.Fatalf("waker schedule = %v, want the request deadline %v", got, deadline)
		}

		limiter := stdperm.NewPendingLimiter(2)
		for range 2 {
			if err := limiter.Add("triage-agent", "local"); err != nil {
				t.Fatalf("Add within the cap: %v", err)
			}
		}
		err := limiter.Add("triage-agent", "local")
		var exceeded *types.LimitExceededError
		if !errors.As(err, &exceeded) || exceeded.Limit != "pending_approvals" {
			t.Fatalf("third Add err = %v, want pending_approvals", err)
		}
		limiter.Release("triage-agent", "local")
		if err := limiter.Add("triage-agent", "local"); err != nil {
			t.Fatalf("Add after Release: %v", err)
		}
	})

	t.Run("compaction-on-long-thread", func(t *testing.T) {
		var requests []types.ModelRequest
		model := compactionModel()
		stack, storeStack, _, _, err := buildStack(&requests, withModel(model))
		if err != nil {
			t.Fatalf("buildStack: %v", err)
		}
		sessions := storeStack.SessionLog
		ctx := types.WithPrincipal(context.Background(), triagePrincipal())
		if _, err := sessions.Append(ctx, "ticket-77", 0, types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: backlogDigest()}},
		}); err != nil {
			t.Fatalf("seed backlog: %v", err)
		}
		conv := newConversation(t, stack)
		if err := sendAll(ctx, conv, "ticket-77", types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "Triage ticket T-77: duplicate charge dispute."}},
		}); err != nil {
			t.Fatalf("send: %v", err)
		}
		if err := sendAll(ctx, conv, "ticket-77", types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "Ticket T-77: the customer asks about the escalation path."}},
		}); err != nil {
			t.Fatalf("second send: %v", err)
		}
		loaded, err := sessions.Load(ctx, "ticket-77")
		if err != nil {
			t.Fatalf("load history: %v", err)
		}
		if !hasDurableCompaction(loaded.Messages) {
			t.Fatalf("persisted history holds no types.Compaction block")
		}
		if model.i != 2 {
			t.Fatalf("scripted turns = %d, want 2", model.i)
		}

		// The control thread: the same seeded backlog and the same
		// two-send shape with small digests stay under the fixture window,
		// so the fold above traces to the window crossing, not to the
		// two-send mechanics.
		var shortRequests []types.ModelRequest
		shortModel := shortThreadModel()
		shortStack, shortStoreStack, _, _, err := buildStack(&shortRequests, withModel(shortModel))
		if err != nil {
			t.Fatalf("buildStack control: %v", err)
		}
		shortSessions := shortStoreStack.SessionLog
		if _, err := shortSessions.Append(ctx, "ticket-78", 0, types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: backlogDigest()}},
		}); err != nil {
			t.Fatalf("seed control backlog: %v", err)
		}
		shortConv := newConversation(t, shortStack)
		if err := sendAll(ctx, shortConv, "ticket-78", types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "Triage ticket T-78: refund queue question."}},
		}); err != nil {
			t.Fatalf("control send: %v", err)
		}
		if err := sendAll(ctx, shortConv, "ticket-78", types.Message{
			Role:   types.RoleUser,
			Blocks: []types.Block{types.Text{Text: "Ticket T-78: the customer asks about the queue status."}},
		}); err != nil {
			t.Fatalf("control second send: %v", err)
		}
		shortLoaded, err := shortSessions.Load(ctx, "ticket-78")
		if err != nil {
			t.Fatalf("load control history: %v", err)
		}
		if hasDurableCompaction(shortLoaded.Messages) {
			t.Fatalf("control thread published a types.Compaction block, want none below the window")
		}
		if shortModel.i != 2 {
			t.Fatalf("control scripted turns = %d, want 2", shortModel.i)
		}
	})
}

// constDecider answers with one fixed verdict and confidence.
type constDecider struct {
	v permission.Verdict
	c float64
}

func (d constDecider) Decide(_ context.Context, _ *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	return types.Decision[permission.Verdict]{Value: d.v, Confidence: d.c}, nil
}
