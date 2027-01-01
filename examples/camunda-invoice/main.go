// Command camunda-invoice walks one offline invoice job through the
// composition an external workflow server would otherwise drive: fetch the
// work item, claim a governed run, let the user task suspend it for
// approval, and re-check live control state on resume through the flow's
// own decider. Memory stores and a fake clock keep it offline: no network,
// no keys.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	stdflags "github.com/victorzhuk/gohan/std/flags"
)

// flow drives one job from fetch to verdict. The test fields shape the
// world the resume path wakes up into.
type flow struct {
	runs        *stores.MemoryRuns
	checkpoints *revokingCheckpoints
	flags       *toggleFlags
	control     *stdflags.Control
	clock       *fakeClock
	origin      types.Principal
	tool        *invoiceTool
	sessions    *stores.MemorySessionLog
	model       *scriptedModel
	stack       *gohan.Stack

	killOnResume   bool
	outageOnResume bool
	revokeOnResume bool
	audit          []string

	approved      bool
	suspendedAt   time.Time
	suspendReason types.SuspendReason
	token         gohan.ResumeToken
	conv          gohan.Conversation
}

// deciderFunc adapts the flow's policy function to the decider seam.
type deciderFunc func(context.Context, *permission.ToolInvocation) (types.Decision[permission.Verdict], error)

func (d deciderFunc) Decide(ctx context.Context, inv *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	return d(ctx, inv)
}

// fakeClock adapts the testkit clock to the store's clock option.
type fakeClock struct{ t time.Time }

func (c *fakeClock) Now() time.Time          { return c.t }
func (c *fakeClock) Advance(d time.Duration) { c.t = c.t.Add(d) }

func newFlow(clock *fakeClock) *flow {
	flags := newToggleFlags(stdflags.NewProvider(map[string]any{"invoice.kill": false}))
	control := &stdflags.Control{
		Flags:          flags,
		FC:             types.FlagContext{Tenant: "acme", Flow: "camunda-invoice"},
		Keys:           []string{"invoice.kill"},
		FreshnessLimit: FreshnessLimit,
		MaxControlWait: MaxControlWait,
		Now:            clock.Now,
	}
	f := &flow{
		runs: stores.NewMemoryRuns(
			stores.WithMemoryRunClock(clock.Now),
			stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
				p, ok := types.PrincipalFrom(ctx)
				return types.RunInfo{Principal: p}, ok
			}),
		),
		flags:    flags,
		control:  control,
		clock:    clock,
		origin:   approverPrincipal("clerk", sendScope, approvalScope),
		tool:     &invoiceTool{},
		sessions: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
		model:    &scriptedModel{},
		checkpoints: &revokingCheckpoints{
			controlWaitCheckpoints: &controlWaitCheckpoints{
				MemoryCheckpoints: stores.NewMemoryCheckpoints(stores.WithMemoryCheckpointClock(clock.Now), stores.WithMemoryCheckpointRunInfo(types.RunInfoFrom)),
				now:               clock.Now,
			},
		},
	}
	return f
}

// revokingCheckpoints strips the send scope from the resumed originator
// when the test models an authority revoked while the run was suspended.
type revokingCheckpoints struct {
	*controlWaitCheckpoints
	revoke bool
}

func stripSendScope(scopes []string) []string {
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		if s != sendScope {
			out = append(out, s)
		}
	}
	return out
}

func (s *revokingCheckpoints) Peek(ctx context.Context, t types.ResumeToken) (stores.Checkpoint, error) {
	cp, err := s.controlWaitCheckpoints.Peek(ctx, t)
	if err == nil && s.revoke {
		cp.Originator.Scopes = stripSendScope(cp.Originator.Scopes)
	}
	return cp, err
}

func (s *revokingCheckpoints) ConsumeIf(ctx context.Context, t types.ResumeToken, expected stores.Checkpoint, in stores.ResumeInput) (stores.Checkpoint, error) {
	if s.revoke {
		expected.Originator.Scopes = []string{sendScope, approvalScope}
	}
	return s.controlWaitCheckpoints.ConsumeIf(ctx, t, expected, in)
}

// controlWaitCheckpoints keeps a suspension token alive past the flow's
// MaxControlWait bound: a stale resume must be rejected by the flow's own
// control-state rule, not by the store's token expiry, which otherwise
// lapses with the suspension lease long before that bound.
type controlWaitCheckpoints struct {
	*stores.MemoryCheckpoints
	now func() time.Time
}

func (s *controlWaitCheckpoints) Put(ctx context.Context, cp stores.Checkpoint) (types.ResumeToken, error) {
	cp.ExpiresAt = s.now().Add(MaxControlWait + time.Hour)
	return s.MemoryCheckpoints.Put(ctx, cp)
}

// conversationFor builds the governed native conversation for the flow
// once and reuses it: a resume token is bound to the conversation that
// minted it, so suspension and resume must drive the same instance. The
// scripted definition is registered at build time with the flow's
// decider, so every side effect is gated before it executes and nothing
// here persists history or results by hand.
func (f *flow) conversationFor() (gohan.Conversation, error) {
	if f.conv != nil {
		return f.conv, nil
	}
	stack, err := gohan.Build(append(std.Defaults(),
		gohan.WithStores(stores.Stores{
			SessionLog:  f.sessions,
			Runs:        f.runs,
			Checkpoints: f.checkpoints,
		}),
		gohan.WithModels(f.model),
		gohan.WithFlags(f.flags),
		gohan.WithControlWait(MaxControlWait),
		gohan.WithLimitBaseline(types.BatchLimits),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "camunda-invoice"},
			Profile: "scripted",
			Tools:   []types.Tool{f.tool},
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				msgs := append([]types.Message{}, in.History...)
				return types.ModelRequest{Messages: append(msgs, in.Input...)}, nil
			},
			Decider:     deciderFunc(f.decide),
			LiveControl: f.liveCheck,
		}),
	)...)
	if err != nil {
		return nil, err
	}
	f.stack = stack
	conv, err := gohan.NewNativeConversation(stack, "camunda-invoice",
		gohan.WithConversationRuns(f.runs),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog(stores.WithMemoryEventLogClock(f.clock.Now))),
		gohan.WithConversationApprovalPolicy(approvalPolicy{}),
	)
	if err != nil {
		return nil, err
	}
	f.conv = conv
	return conv, nil
}

// decide is the flow's tool policy: before the approval arrives every
// side effect asks, and the live flags control plus the gate scope check
// own the post-approval verdicts.
func (f *flow) decide(_ context.Context, _ *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	if !f.approved {
		return types.Decision[permission.Verdict]{}, nil
	}
	return types.Decision[permission.Verdict]{Value: permission.Allow, Confidence: 1}, nil
}

func (f *flow) liveCheck(ctx context.Context, inv *permission.ToolInvocation) (types.TaintAction, string) {
	action, reason := f.control.Check(ctx, inv)
	if action == types.TaintDeny && f.killOnResume {
		f.audit = append(f.audit, "flag_denied")
	}
	return action, reason
}

// suspendForApproval runs the user task: the governed send suspends the
// run on the pending side effect and the token rides the suspension.
func (f *flow) suspendForApproval(ctx context.Context, job invoiceJob) (bool, error) {
	conv, err := f.conversationFor()
	if err != nil {
		return false, err
	}
	ctx = types.WithPrincipal(ctx, f.origin)
	// The idempotency key names the run's operation.
	ctx = types.WithIdempotencyKey(ctx, job.OperationID)
	var suspended bool
	for ev, err := range conv.Send(ctx, "invoice-"+job.OperationID, userTurn(job)) {
		if err != nil {
			return suspended, err
		}
		if s, ok := ev.(types.Suspended); ok {
			suspended, f.token, f.suspendedAt, f.suspendReason = true, s.Token, f.clock.Now(), s.Reason
		}
	}
	return suspended, nil
}

// Process composes one job offline: start the governed run, let the user
// task suspend it for approval, grant the approval, and resume. The
// resume path owns the final verdict.
func (f *flow) Process(ctx context.Context, job invoiceJob) (outcome, error) {
	out := outcome{reason: types.SuspendReason("approval required")}
	suspended, err := f.suspendForApproval(ctx, job)
	if err != nil {
		return out, err
	}
	out.suspended = suspended
	if suspended && f.suspendReason != "" {
		out.reason = f.suspendReason
	}
	if !suspended {
		out.executed = len(f.tool.ran()) > 0
		return out, nil
	}
	f.audit = append(f.audit, "approved")
	return f.Resume(ctx, job)
}

// Resume grants the pending approval and drives the post-approval half:
// the decider's live re-checks and the verdict.
func (f *flow) Resume(ctx context.Context, job invoiceJob) (outcome, error) {
	conv, err := f.conversationFor()
	if err != nil {
		return outcome{}, err
	}
	var out outcome
	token := f.token
	if token == "" {
		return out, errors.New("no suspension token to resume")
	}
	f.flags.SetReachable(!f.outageOnResume)
	f.flags.SetKill(f.killOnResume)
	f.checkpoints.revoke = f.revokeOnResume
	f.approved = true
	f.token = ""
	for ev, err := range conv.Resume(types.WithPrincipal(ctx, f.origin), token, gohan.Approve()) {
		if err != nil {
			return out, err
		}
		if s, ok := ev.(types.Suspended); ok {
			out.suspended = true
			out.reason = s.Reason
			f.token, f.suspendedAt = s.Token, f.clock.Now()
		}
	}
	out.executed = len(f.tool.ran()) > 0
	if !out.executed {
		if msg, ok := f.denialFromHistory(ctx, job); ok {
			out.denied = true
			out.reason = types.SuspendReason(msg)
		}
	}
	return out, nil
}

func (f *flow) denialFromHistory(ctx context.Context, job invoiceJob) (string, bool) {
	h, err := f.sessions.Load(types.WithPrincipal(ctx, f.origin), "invoice-"+job.OperationID)
	if err != nil {
		return "", false
	}
	last := ""
	for _, m := range h.Messages {
		for _, b := range m.Blocks {
			if r, ok := b.(types.ToolResult); ok && r.Error != nil {
				last = r.Error.Message
			}
		}
	}
	return last, last != ""
}

func userTurn(job invoiceJob) types.Message {
	return types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: "send invoice " + job.Invoice}},
	}
}

// Run processes the first queued job end to end; main prints the verdict.
func Run(ctx context.Context) (outcome, error) {
	clock := &fakeClock{t: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)}
	f := newFlow(clock)
	queue := newJobQueue(invoiceJob{
		OperationID: "INV-2026-0042",
		Invoice:     "INV-2026-0042",
		AmountCents: 149500,
	})
	job, ok := queue.Fetch()
	if !ok {
		return outcome{}, errors.New("queue empty")
	}
	return f.Process(ctx, job)
}

func runExplain(w io.Writer) error {
	clock := &fakeClock{t: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)}
	f := newFlow(clock)
	if _, err := f.conversationFor(); err != nil {
		return err
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/explain?flow=camunda-invoice", nil)
	std.ExplainHandler(f.stack).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return fmt.Errorf("explain: status %d: %s", rec.Code, rec.Body.String())
	}
	_, err := w.Write(rec.Body.Bytes())
	return err
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "explain" {
		if err := runExplain(os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "camunda-invoice:", err)
			os.Exit(1)
		}
		return
	}
	out, err := Run(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "camunda-invoice:", err)
		os.Exit(1)
	}
	switch {
	case out.executed:
		fmt.Println("invoice.send executed")
	case out.denied:
		fmt.Println("invoice.send denied:", out.reason)
	case out.suspended:
		fmt.Println("run suspended:", out.reason)
	}
}
