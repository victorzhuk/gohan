package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/adapter/jev"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/skills"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

// triagePrincipal is the desk agent: it may read and write the session but
// carries no approve scope, so every refund or email ask stays pending.
func triagePrincipal() types.Principal {
	return types.Principal{
		Tenant:  "local",
		Subject: "triage-agent",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite},
	}
}

// approverPrincipal is the desk operator: session access plus the
// approve:refund_ticket scope the tier policy names for the medium-risk
// refund ask.
func approverPrincipal() types.Principal {
	return types.Principal{
		Tenant:  "local",
		Subject: "ops-oncall",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, "approve:refund_ticket"},
	}
}

type ticketLabel string

type ticketEntities struct {
	OrderID     string `json:"order_id"`
	AmountCents int    `json:"amount_cents" min:"0"`
}

type draftedReply struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

type ticketTriage struct {
	Label    ticketLabel
	Entities ticketEntities
	Reply    draftedReply
}

// ticketDocument is the ticket body one pipeline invocation triages.
func ticketDocument(l ticketLabel) []types.Block {
	return []types.Block{types.Text{Text: fmt.Sprintf(
		"Ticket from the support topic, channel email. Category hint: %s. The customer reports a duplicate charge on order A-1001 and asks for 4990 cents back.",
		string(l),
	)}}
}

func jsontextArgs(s string) (v jsontext.Value) {
	return jsontext.Value(s)
}

func respondCall(id, payload string) types.ModelChunk {
	return types.ModelChunk{ToolUse: &types.ToolUse{ID: id, Name: "gohan_respond", Args: jsontextArgs(payload)}}
}

func turnUsage(in, out int) *types.Usage {
	return &types.Usage{InputTokens: in, OutputTokens: out}
}

// pipelineModel scripts one triage invocation: classify, extract the
// entities, draft the reply, score it once above the refine threshold.
func pipelineModel() *scriptedTurns {
	return &scriptedTurns{turns: [][]types.ModelChunk{
		{respondCall("call_classify", `{"label":"refund"}`), {Finish: types.FinishToolUse, Usage: turnUsage(120, 10)}},
		{respondCall("call_entities", `{"order_id":"A-1001","amount_cents":4990}`), {Finish: types.FinishToolUse, Usage: turnUsage(140, 20)}},
		{respondCall("call_draft", `{"subject":"Refund approved for order A-1001","body":"We confirmed the duplicate charge and returned 4990 cents."}`), {Finish: types.FinishToolUse, Usage: turnUsage(160, 30)}},
		{respondCall("call_judge", `{"score":0.9}`), {Finish: types.FinishStop, Usage: turnUsage(180, 10)}},
	}}
}

// skillsRunModel scripts one run whose only purpose is the assembled
// request: the static-slot catalog must name the refund-dispute procedure.
func skillsRunModel() *scriptedTurns {
	return &scriptedTurns{turns: [][]types.ModelChunk{
		{{Kind: types.DeltaText, Delta: "Refund tickets follow the refund-dispute procedure."}, {Finish: types.FinishStop, Usage: turnUsage(100, 10)}},
	}}
}

// batchModel scripts one turn that issues three tool calls at once, the
// batch whose admission the narrow and wide run limits judge, then the
// closing text turn.
func batchModel() *scriptedTurns {
	calls := []types.ToolUse{
		{ID: "call_lookup_1", Name: "lookup_ticket", Args: jsontextArgs(`{"ticket":"T-1"}`)},
		{ID: "call_lookup_2", Name: "lookup_ticket", Args: jsontextArgs(`{"ticket":"T-2"}`)},
		{ID: "call_lookup_3", Name: "lookup_ticket", Args: jsontextArgs(`{"ticket":"T-3"}`)},
	}
	return &scriptedTurns{turns: [][]types.ModelChunk{
		{{ToolUse: &calls[0]}, {ToolUse: &calls[1]}, {ToolUse: &calls[2]}, {Finish: types.FinishToolUse, Usage: turnUsage(120, 20)}},
		{{Kind: types.DeltaText, Delta: "Three tickets looked up."}, {Finish: types.FinishStop, Usage: turnUsage(140, 10)}},
	}}
}

// compactionModel scripts the two-send thread: the first send closes with a
// digest big enough that the reloaded second send crosses the fixture
// window and folds the covered prefix before its final answer.
func compactionModel() *scriptedTurns {
	return &scriptedTurns{turns: [][]types.ModelChunk{
		{{Kind: types.DeltaText, Delta: interimThreadDigest()}, {Finish: types.FinishStop, Usage: turnUsage(200, 60)}},
		{{Kind: types.DeltaText, Delta: "Ticket T-77 stays a refund dispute; the folded summary carries the earlier thread."}, {Finish: types.FinishStop, Usage: turnUsage(180, 20)}},
	}}
}

// refineRetryModel scripts one triage invocation whose first draft scores
// below the refine threshold: the judge refuses 0.4, the loop re-drafts
// exactly once, and the second score of 0.9 accepts.
func refineRetryModel() *scriptedTurns {
	return &scriptedTurns{turns: [][]types.ModelChunk{
		{respondCall("call_classify", `{"label":"refund"}`), {Finish: types.FinishToolUse, Usage: turnUsage(120, 10)}},
		{respondCall("call_entities", `{"order_id":"A-1001","amount_cents":4990}`), {Finish: types.FinishToolUse, Usage: turnUsage(140, 20)}},
		{respondCall("call_draft", `{"subject":"Refund approved for order A-1001","body":"We confirmed the duplicate charge."}`), {Finish: types.FinishToolUse, Usage: turnUsage(160, 30)}},
		{respondCall("call_judge", `{"score":0.4}`), {Finish: types.FinishStop, Usage: turnUsage(180, 10)}},
		{respondCall("call_redraft", `{"subject":"Refund approved for order A-1001 (revised)","body":"We confirmed the duplicate charge and returned 4990 cents."}`), {Finish: types.FinishToolUse, Usage: turnUsage(200, 30)}},
		{respondCall("call_judge_2", `{"score":0.9}`), {Finish: types.FinishStop, Usage: turnUsage(220, 10)}},
	}}
}

// refundDeliveryModel scripts the governed refund delivery: the first turn
// issues the refund_ticket call the gate holds for approval, the second
// turn closes the run after the approved call executes.
func refundDeliveryModel() *scriptedTurns {
	return &scriptedTurns{turns: [][]types.ModelChunk{
		{
			{ToolUse: &types.ToolUse{ID: "call_refund_1", Name: refundToolName, Args: jsontextArgs(`{"ticket":"T-1001","order":"A-1001","cents":4990}`)}},
			{Finish: types.FinishToolUse, Usage: turnUsage(150, 20)},
		},
		{{Kind: types.DeltaText, Delta: "Refund for ticket T-1001 executed and recorded."}, {Finish: types.FinishStop, Usage: turnUsage(170, 10)}},
	}}
}

// shortThreadModel scripts the two-send control thread: both sends stay
// small, so the reloaded second send never crosses the fixture window.
func shortThreadModel() *scriptedTurns {
	return &scriptedTurns{turns: [][]types.ModelChunk{
		{{Kind: types.DeltaText, Delta: "Ticket T-78 asks about the refund queue."}, {Finish: types.FinishStop, Usage: turnUsage(120, 10)}},
		{{Kind: types.DeltaText, Delta: "Ticket T-78 stays answered; nothing folds."}, {Finish: types.FinishStop, Usage: turnUsage(140, 10)}},
	}}
}

func interimThreadDigest() string {
	return "Interim triage digest: the refund queue holds one disputed duplicate charge. " + strings.Repeat("thread digest paragraph ", 400)
}

// backlogDigest is the pre-run backlog: store-canonical history small
// enough that the first send stays under the fixture window.
func backlogDigest() string {
	return "triage backlog: earlier answered tickets. " + strings.Repeat("backlog digest line ", 20)
}

// scriptedTurns replays fixed chunk sequences, one per model call. It is
// safe for one sequential run, which is all a demo needs.
type scriptedTurns struct {
	turns [][]types.ModelChunk
	i     int
}

func (m *scriptedTurns) Profile() types.ModelProfile {
	return types.ModelProfile{Name: "scripted", ContextWindow: 2000}
}

func (m *scriptedTurns) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	// The detached title child run reuses this model: it gets a fixed
	// answer that leaves the scripted primary turns untouched.
	if req.Metadata.CostTags.Feature == "title" {
		return func(yield func(types.ModelChunk, error) bool) {
			yield(types.ModelChunk{Kind: types.DeltaText, Delta: `"Duplicate Charge Refund"`}, nil)
		}
	}
	return func(yield func(types.ModelChunk, error) bool) {
		if m.i >= len(m.turns) {
			yield(types.ModelChunk{}, errors.New("gohantest: no scripted turns left"))
			return
		}
		for _, c := range m.turns[m.i] {
			if !yield(c, nil) {
				return
			}
		}
		m.i++
	}
}

// fixtureTools builds the offline tool doubles: the ticket lookup the
// scripted batch draws on, the refund effect the gate holds for approval,
// and the email sender the taint policy judges as exfiltration.
func fixtureTools() []types.Tool {
	lookup := gohantest.NewFakeTool("lookup_ticket",
		gohantest.WithToolSpec(func(s *types.ToolSpec) {
			s.Description = "Look up one support ticket."
			s.Effect = types.ReadOnly
		}),
		gohantest.WithToolResult(types.ToolResult{
			Outcome: types.Succeeded,
			Content: []types.Block{types.Text{Text: "ticket opened by the customer, duplicate charge disputed"}},
		}),
	)
	refund := gohantest.NewFakeTool("refund_ticket",
		gohantest.WithToolSpec(func(s *types.ToolSpec) {
			s.Description = "Refund the disputed amount to the original payment method."
			s.Effect = types.SideEffect
			s.Risk = types.RiskMedium
		}),
		gohantest.WithToolResult(types.ToolResult{
			Outcome: types.Succeeded,
			Content: []types.Block{types.Text{Text: "refund executed"}},
		}),
	)
	email := gohantest.NewFakeTool("send_email",
		gohantest.WithToolSpec(func(s *types.ToolSpec) {
			s.Description = "Send the drafted reply to the customer."
			s.Effect = types.SideEffect
			s.Capabilities.Exfil = true
		}),
		gohantest.WithToolResult(types.ToolResult{
			Outcome: types.Succeeded,
			Content: []types.Block{types.Text{Text: "email sent"}},
		}),
	)
	return []types.Tool{lookup, refund, email}
}

// skillCatalog is the procedural knowledge the desk runs on: the
// refund-dispute procedure names refund_ticket as its required tool.
func skillCatalog() map[string]skills.Skill {
	procedure := skills.Skill{
		SkillMeta: skills.SkillMeta{
			Name:          "refund_dispute_procedure",
			Description:   "Steps for a disputed duplicate charge: evidence check, one refund, drafted reply, escalation above the desk limit.",
			RequiredTools: []string{"refund_ticket"},
			Trust:         types.Trusted,
			Hash:          "8f1c42aa56d0e7b31c9d2f6a4b8e05c7d3a91f6b2e8c4d0a7b3519fa6d28ce40",
		},
		Body: strings.Join([]string{
			"# Refund dispute procedure",
			"",
			"1. Confirm the duplicate charge on the order the ticket names.",
			"2. Execute refund_ticket once for the disputed amount.",
			"3. Draft the reply from the extracted entities and send it.",
			"4. Escalate per escalation-matrix.md above the desk limit.",
		}, "\n"),
		Resources: []string{"escalation-matrix.md"},
	}
	return map[string]skills.Skill{procedure.Name: procedure}
}

// mapSkills serves the catalog from memory; WithTrust marks it trusted, so
// the desk may load bodies without a filesystem source.
type mapSkills map[string]skills.Skill

func (m mapSkills) List(_ context.Context) ([]skills.SkillMeta, error) {
	out := make([]skills.SkillMeta, 0, len(m))
	for _, s := range m {
		out = append(out, s.SkillMeta)
	}
	return out, nil
}

func (m mapSkills) Load(_ context.Context, name string) (skills.Skill, error) {
	s, ok := m[name]
	if !ok {
		return skills.Skill{}, fmt.Errorf("skills: %q not in catalog", name)
	}
	return s, nil
}

func (m mapSkills) Resource(_ context.Context, name, path string) (io.ReadCloser, error) {
	s, ok := m[name]
	if !ok {
		return nil, fmt.Errorf("skills: %q not in catalog", name)
	}
	for _, r := range s.Resources {
		if r == path {
			return io.NopCloser(strings.NewReader("escalate to the payments duty lead above 50000 cents.")), nil
		}
	}
	return nil, fmt.Errorf("skills: %q has no resource %q", name, path)
}

const refundToolName = "refund_ticket"

type refundTicket struct {
	Ticket string `json:"ticket"`
	Order  string `json:"order"`
	Cents  int    `json:"cents"`
}

// ticketMessage is the delivered payload text one refund delivery carries
// into the governed conversation.
func ticketMessage(t refundTicket) string {
	return fmt.Sprintf("Ticket %s: refund the duplicate charge on order %s, %d cents.", t.Ticket, t.Order, t.Cents)
}

// topicDeliverer stands in for the topic consumer: at-least-once delivery
// maps onto at most one refund effect, keyed by the canonical journal
// fingerprint of the ticket payload. The first delivery drives the
// governed conversation, whose refund_ticket ask suspends the run until
// the desk operator approves; the journaled effect executes under the
// approved call. A redelivery replays the recorded journal result without
// touching the effect.
type topicDeliverer struct {
	conv    gohan.Conversation
	journal stores.Journal
	asks    int
}

func newTopicDeliverer(conv gohan.Conversation, journal stores.Journal) *topicDeliverer {
	return &topicDeliverer{conv: conv, journal: journal}
}

// deliver runs the refund once per fingerprint. A first delivery sends the
// ticket through the governed flow, resolves the human-approval ask with
// the operator's approval and reads the recorded result back from the
// journal; a redelivery replays that result without a second effect.
func (d *topicDeliverer) deliver(ctx context.Context, session string, t refundTicket) (types.ToolResult, bool, error) {
	args, err := json.Marshal(t)
	if err != nil {
		return types.ToolResult{}, false, err
	}
	fp := std.CanonicalFingerprint(refundToolName, args)
	sendCtx := types.WithPrincipal(ctx, triagePrincipal())
	sendCtx = types.WithIdempotencyKey(sendCtx, t.Ticket)
	msg := types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: ticketMessage(t)}}}
	var susp types.Suspended
	for ev, err := range d.conv.Send(sendCtx, session, msg) {
		if err != nil {
			return types.ToolResult{}, false, err
		}
		if s, ok := ev.(types.Suspended); ok {
			susp = s
		}
	}
	if res, err := d.recorded(ctx, session, fp); err != nil {
		return types.ToolResult{}, false, err
	} else if res != nil {
		return *res, true, nil
	}
	if susp.Reason != types.HumanApproval {
		return types.ToolResult{}, false, fmt.Errorf("delivery of ticket %s suspended with %v, want human_approval", t.Ticket, susp.Reason)
	}
	req, ok := susp.Payload.(permission.ApprovalRequest)
	if !ok || req.Call.Name != refundToolName {
		return types.ToolResult{}, false, fmt.Errorf("refund ask payload %T, want the refund_ticket approval", susp.Payload)
	}
	d.asks++
	approveCtx := types.WithPrincipal(ctx, approverPrincipal())
	for _, err := range d.conv.Resume(approveCtx, susp.Token, gohan.Approve()) {
		if err != nil {
			return types.ToolResult{}, false, err
		}
	}
	res, err := d.recorded(ctx, session, fp)
	if err != nil {
		return types.ToolResult{}, false, err
	}
	if res == nil {
		return types.ToolResult{}, false, fmt.Errorf("approved delivery of ticket %s recorded no journal result", t.Ticket)
	}
	return *res, false, nil
}

// recorded reads the completed journal entry the governed path wrote for
// the ticket's refund fingerprint.
func (d *topicDeliverer) recorded(ctx context.Context, session string, fp stores.Fingerprint) (*types.ToolResult, error) {
	entries, err := d.journal.ByFingerprint(ctx, session, fp)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.State == stores.Completed {
			res := e.Result
			return &res, nil
		}
	}
	return nil, nil
}

// customerRecordText is the retrieved customer block the taint window
// carries: its email address is the string the email call must not export.
const customerRecordText = "CRM record for vip-88410@example.test: plan enterprise, renewal March."

func customerLookupResult() types.ToolResult {
	return types.ToolResult{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginTool, Name: "crm_lookup"}},
		ID:        "call_crm_lookup",
		Outcome:   types.Succeeded,
		Content:   []types.Block{types.Text{Text: customerRecordText}},
	}
}

func emailArgs() jsontext.Value {
	return jsontext.Value(`{"to":"vip-88410@example.test","body":"Your refund for order A-1001 is on its way."}`)
}

// recordingWaker records every expiry the queue arms, so the test can read
// the deadline the request itself carried.
type recordingWaker struct {
	mu        sync.Mutex
	scheduled map[string]time.Time
}

func newRecordingWaker() *recordingWaker {
	return &recordingWaker{scheduled: map[string]time.Time{}}
}

func (w *recordingWaker) Schedule(token string, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.scheduled[token] = at
}

// policyDecider is the fixture desk policy: lookups and skill reads pass,
// the refund and the email ask.
type policyDecider map[string]permission.Verdict

func (p policyDecider) Decide(_ context.Context, inv *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	v, ok := p[inv.Spec.Name]
	if !ok {
		return types.Decision[permission.Verdict]{Value: permission.Ask}, nil
	}
	return types.Decision[permission.Verdict]{Value: v, Confidence: 1}, nil
}

// jevEndpointClient is the live Jev transport the configured endpoint
// selects: one POST of the request envelope per decision. No official Jev
// API exists, so an offline run constructs no client and dials nothing.
type jevEndpointClient struct {
	endpoint string
}

func (c jevEndpointClient) Decide(ctx context.Context, req jev.Request) (int, []byte, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return 0, nil, fmt.Errorf("jev request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, fmt.Errorf("jev request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return 0, nil, fmt.Errorf("jev transport: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err = io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return res.StatusCode, nil, fmt.Errorf("jev response: %w", err)
	}
	return res.StatusCode, body, nil
}

// labelRouter maps the classified label onto its route key in process.
type labelRouter struct{}

func (labelRouter) Decide(_ context.Context, l ticketLabel) (types.Decision[string], error) {
	if l == "refund" {
		return types.Decision[string]{Value: "refund_dispute", Confidence: 1}, nil
	}
	return types.Decision[string]{Value: string(l), Confidence: 1}, nil
}
