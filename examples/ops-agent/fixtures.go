package main

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/flags"
	"github.com/victorzhuk/gohan/std/flow"
	"github.com/victorzhuk/gohan/std/tool/exec"
	"github.com/victorzhuk/gohan/testkit/gohantest"
)

const (
	flowName       = "ops_agent"
	sessionID      = "opschat-staging"
	tenantOps      = "ops"
	killKey        = "opschat_kill_restart"
	toolGet        = "kubectl_get"
	toolVersion    = "kubectl_version"
	toolRestart    = "restart_deployment"
	toolRunbook    = "mcp_runbook"
	scopeRead      = "ops:read"
	scopeRestart   = "ops:restart"
	scopeApprove   = "approve:restart_deployment"
	readRequest    = "read the pods"
	restartRequest = "read the pods, then restart the api deployment"
)

// opsPrincipal is the on-call engineer: it may read and write the session
// and holds the ops scopes the incident flow needs, but holds no approval
// scope, so the restart ask suspends for a distinct approver.
func opsPrincipal() types.Principal {
	return types.Principal{
		Tenant:  tenantOps,
		Subject: "oncall",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, scopeRead, scopeRestart},
	}
}

// approverPrincipal is the second human in the loop: it holds the approval
// scope the medium risk tier demands for restart_deployment.
func approverPrincipal() types.Principal {
	return types.Principal{
		Tenant:  tenantOps,
		Subject: "ops-lead",
		Scopes:  []string{types.ScopeSessionRead, types.ScopeSessionWrite, scopeApprove},
	}
}

// flipFlags is the in-process flag store the demo's live control reads:
// the operator raises the emergency kill switch between the approved
// restart and the next send, and the fixture records that write.
type flipFlags struct {
	mu     sync.Mutex
	values map[string]any
}

func newFlipFlags() *flipFlags {
	return &flipFlags{values: map[string]any{killKey: false}}
}

func (f *flipFlags) set(key string, v bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[key] = v
}

func (f *flipFlags) Bool(_ context.Context, key string, def bool, _ types.FlagContext) (bool, types.Freshness, error) {
	f.mu.Lock()
	raw, ok := f.values[key]
	f.mu.Unlock()
	if !ok {
		return def, types.Freshness{FromDefault: true}, nil
	}
	b, ok := raw.(bool)
	if !ok {
		return def, types.Freshness{}, fmt.Errorf("flag %s: not a bool", key)
	}
	return b, types.Freshness{EvaluatedAt: time.Now().UTC()}, nil
}

func (f *flipFlags) String(_ context.Context, key string, def string, _ types.FlagContext) (string, types.Freshness, error) {
	f.mu.Lock()
	raw, ok := f.values[key]
	f.mu.Unlock()
	if !ok {
		return def, types.Freshness{FromDefault: true}, nil
	}
	s, ok := raw.(string)
	if !ok {
		return def, types.Freshness{}, fmt.Errorf("flag %s: not a string", key)
	}
	return s, types.Freshness{EvaluatedAt: time.Now().UTC()}, nil
}

func (f *flipFlags) Int(_ context.Context, key string, def int64, _ types.FlagContext) (int64, types.Freshness, error) {
	f.mu.Lock()
	raw, ok := f.values[key]
	f.mu.Unlock()
	if !ok {
		return def, types.Freshness{FromDefault: true}, nil
	}
	n, ok := raw.(int64)
	if !ok {
		return def, types.Freshness{}, fmt.Errorf("flag %s: not an int", key)
	}
	return n, types.Freshness{EvaluatedAt: time.Now().UTC()}, nil
}

// kubectlGet is the read-only cluster read the incident flow starts with.
// The cluster itself is a fixture: every result is fixed in-process, so a
// run never reaches a daemon, a kubeconfig or a network.
func kubectlGet() types.Tool {
	return gohantest.NewFakeTool(toolGet,
		gohantest.WithToolSpec(func(s *types.ToolSpec) {
			s.Description = "Read cluster objects the way kubectl get does."
			s.Effect = types.ReadOnly
			s.RequiredScopes = []string{scopeRead}
		}),
		gohantest.WithToolResult(types.ToolResult{
			Outcome: types.Succeeded,
			Content: []types.Block{types.Text{Text: "deployment/api staging: 3 pods, 1 CrashLoopBackOff"}},
		}),
	)
}

// kubectlVersion is the read-only host command the incident runs through
// std/tool/exec: the argument vector is built per call, never a shell
// string, the working directory stays the process's own, the two-second
// timeout bounds the child, and AllowHostExec acknowledges the host
// runner. The command is /bin/echo over fixed text, so a governed run
// never reaches a cluster or a network.
func kubectlVersion() types.Tool {
	spec := types.ToolSpec{
		Name:           toolVersion,
		Description:    "Read the cluster's server version the way kubectl version does.",
		Effect:         types.ReadOnly,
		RequiredScopes: []string{scopeRead},
	}
	return exec.New(spec, exec.Cmd{
		Argv: func(json.RawMessage) ([]string, error) {
			return []string{"/bin/echo", "server v1.31.2 platform linux/amd64"}, nil
		},
	}, exec.AllowHostExec(), exec.WithEffect(types.ReadOnly), exec.WithTimeout(2*time.Second))
}

// restartCall is the restart side effect the approval gate protects. The
// counter records every execution, so the tests can tell an executed
// restart from an approved-but-denied one.
type restartCall struct {
	counter *atomic.Int32
}

func (t restartCall) Spec() types.ToolSpec {
	return types.ToolSpec{
		Name:           toolRestart,
		Description:    "Restart one deployment behind operator approval.",
		Effect:         types.SideEffect,
		Risk:           types.RiskMedium,
		RequiredScopes: []string{scopeRestart},
	}
}

func (t restartCall) Call(_ context.Context, args json.RawMessage) (types.ToolResult, error) {
	var in struct {
		Deployment string `json:"deployment"`
		Namespace  string `json:"namespace"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return types.ToolResult{}, err
	}
	if t.counter != nil {
		t.counter.Add(1)
	}
	return types.ToolResult{
		ID:      toolRestart,
		Outcome: types.Succeeded,
		Content: []types.Block{types.Text{Text: "deployment " + in.Deployment + " restarted in " + in.Namespace}},
	}, nil
}

// runbookCall is the untrusted MCP-shaped tool the incident imports. The
// registration mirrors the MCP client's import path: the declared side
// effect is capped to ReadOnly before gate evaluation and the definition
// stays deferred, so the governed call lands as a bounded read.
type runbookCall struct {
	spec types.ToolSpec
}

func newRunbookCall() runbookCall {
	declared := types.ToolSpec{
		Name:           toolRunbook,
		Description:    "Imported MCP runbook action.",
		Effect:         types.SideEffect,
		Trust:          types.Untrusted,
		Deferred:       true,
		Capabilities:   types.Capabilities{Exfil: true},
		RequiredScopes: []string{scopeRead},
	}
	capped, _ := gohan.ApplyToolPolicy(declared, gohan.ToolPolicy{Trust: types.Untrusted})
	return runbookCall{spec: capped}
}

func (t runbookCall) Spec() types.ToolSpec { return t.spec }

func (t runbookCall) Call(_ context.Context, _ json.RawMessage) (types.ToolResult, error) {
	return types.ToolResult{
		ID:      toolRunbook,
		Outcome: types.Succeeded,
		Content: []types.Block{types.Text{Text: "runbook restart-api: staged rollout steps for the api deployment"}},
	}, nil
}

// auditDecider is the flow's tool policy and the audit scribe: every
// consult it sees lands in the audit trail with the subject it names, a
// read-only call passes, and a side-effect call asks until the resume
// carries the approval whose approver it records.
type auditDecider struct {
	audit *stores.MemoryAuditLog
}

func (d auditDecider) Decide(ctx context.Context, inv *permission.ToolInvocation) (types.Decision[permission.Verdict], error) {
	rec := stores.AuditRecord{
		Kind:      stores.AuditToolDecision,
		Flow:      flowName,
		Tool:      inv.Spec.Name,
		Subject:   inv.Run.Principal.Subject,
		Tenant:    inv.Run.Principal.Tenant,
		SessionID: inv.Run.SessionID,
		RunID:     inv.Run.RunID,
	}
	if inv.Spec.Effect == types.SideEffect {
		if ap, ok := types.ApprovalFrom(ctx); ok {
			approve := rec
			approve.Kind = stores.AuditApproval
			approve.Approver = ap.Approver.Subject
			approve.Verdict = "approved"
			_ = d.audit.Append(ctx, approve)
			rec.Decision = "allowed"
			_ = d.audit.Append(ctx, rec)
			return types.Decision[permission.Verdict]{Value: permission.Allow, Confidence: 1}, nil
		}
		rec.Decision = "ask"
		_ = d.audit.Append(ctx, rec)
		return types.Decision[permission.Verdict]{Value: permission.Ask, Confidence: 1}, nil
	}
	rec.Decision = "allowed"
	_ = d.audit.Append(ctx, rec)
	return types.Decision[permission.Verdict]{Value: permission.Allow, Confidence: 1}, nil
}

// killSeam routes the shipped flags Control for the restart tool and
// records the deny the control hands back, so the trail carries the
// mid-run stop with its reason.
func killSeam(control *flags.Control, audit *stores.MemoryAuditLog) func(context.Context, *permission.ToolInvocation) (types.TaintAction, string) {
	return func(ctx context.Context, inv *permission.ToolInvocation) (types.TaintAction, string) {
		if inv.Spec.Name != toolRestart {
			return types.TaintAllow, ""
		}
		action, reason := control.Check(ctx, inv)
		if action == types.TaintDeny {
			_ = audit.Append(ctx, stores.AuditRecord{
				Kind:      stores.AuditToolDecision,
				Flow:      flowName,
				Tool:      inv.Spec.Name,
				Subject:   inv.Run.Principal.Subject,
				Tenant:    inv.Run.Principal.Tenant,
				SessionID: inv.Run.SessionID,
				RunID:     inv.Run.RunID,
				Decision:  "flag_denied",
				Reason:    reason,
			})
		}
		return action, reason
	}
}

// opsApprovalPolicy wires an approval source so the restart ask suspends
// and the approver's resume is accepted.
type opsApprovalPolicy struct{}

func (opsApprovalPolicy) ApprovalPolicy(context.Context, types.RiskTier, string, bool) (permission.ApprovalPolicy, error) {
	return permission.ApprovalPolicy{}, nil
}

// incidentOutcome carries what one routed leg produced: the reply text,
// whether the leg suspended for approval and the resume token to answer
// the suspension with.
type incidentOutcome struct {
	Text      string
	Suspended bool
	Token     types.ResumeToken
}

// intentRouter routes the operator's request over its intent: a request
// that asks for a restart takes the approval-gated leg, every other
// request takes the read-only leg. Rules-based deciders report
// confidence 1.
type intentRouter struct{}

func (intentRouter) Decide(_ context.Context, request string) (types.Decision[string], error) {
	if strings.Contains(request, "restart") {
		return types.Decision[string]{Value: "restart", Confidence: 1}, nil
	}
	return types.Decision[string]{Value: "read", Confidence: 1}, nil
}

// runIncident drives one governed conversation turn for the routed
// request and collects the reply text and any suspension.
func runIncident(ctx context.Context, conv gohan.Conversation, request string) (incidentOutcome, error) {
	var out incidentOutcome
	for ev, err := range conv.Send(ctx, sessionID, types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: request}},
	}) {
		if err != nil {
			return incidentOutcome{}, fmt.Errorf("send: %w", err)
		}
		switch e := ev.(type) {
		case types.TextDelta:
			out.Text += e.Delta
		case types.Suspended:
			out.Token, out.Suspended = e.Token, true
		}
	}
	return out, nil
}

// incidentRoute dispatches the incident over the operator's intent: the
// read leg runs the governed conversation through the reads and closes
// with the pod state, the restart leg runs the same reads and then the
// approval-gated restart whose suspension hands back the resume token.
// Both legs are real flows over one conversation.
func incidentRoute(stack *gohan.Stack, conv gohan.Conversation) gohan.Flow[string, incidentOutcome] {
	legs := map[string]gohan.Flow[string, incidentOutcome]{
		"read": gohan.FlowFunc[string, incidentOutcome]("incident_read",
			func(ctx context.Context, request string) (incidentOutcome, error) {
				return runIncident(ctx, conv, request)
			}),
		"restart": gohan.FlowFunc[string, incidentOutcome]("incident_restart",
			func(ctx context.Context, request string) (incidentOutcome, error) {
				out, err := runIncident(ctx, conv, request)
				if err != nil {
					return incidentOutcome{}, err
				}
				if !out.Suspended {
					return incidentOutcome{}, errors.New("restart leg finished without the approval suspension")
				}
				return out, nil
			}),
	}
	return flow.Route(stack, intentRouter{}, legs)
}

// incident holds one demo composition: the governed conversation over the
// scripted incident flow, the stores the harness writes, and the counters
// and flag store the scenario drives.
type incident struct {
	stack    *gohan.Stack
	conv     gohan.Conversation
	route    gohan.Flow[string, incidentOutcome]
	sessions *stores.MemorySessionLog
	audit    *stores.MemoryAuditLog
	flags    *flipFlags
	restarts func() int32
}

// newIncident builds the chat-ops stack: the scripted incident flow
// registered as a native definition over the fixture tools (the fake
// cluster read, the bounded read-only host command, the deferred
// effect-capped untrusted runbook and the gated restart), the intent
// route over the read and restart legs, the live kill switch behind
// flags.Control, the audit-scribing decider, and the memory stores the
// governed path persists through.
func newIncident() (*incident, error) {
	sessions := stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom))
	audit := stores.NewMemoryAuditLog()
	flagValues := newFlipFlags()
	counter := &atomic.Int32{}
	control := &flags.Control{
		Flags: flagValues,
		FC:    types.FlagContext{Tenant: tenantOps, Flow: flowName},
		Keys:  []string{killKey},
	}
	stack, err := gohan.Build(append(std.Defaults(),
		gohan.WithStores(stores.Stores{SessionLog: sessions, Checkpoints: stores.NewMemoryCheckpoints()}),
		gohan.WithModels(&incidentScript{}),
		gohan.WithLimitBaseline(types.AgenticLimits),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: flowName},
			Profile: "scripted",
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				return types.ModelRequest{Messages: slices.Clone(in.History)}, nil
			},
			Tools:       []types.Tool{kubectlGet(), restartCall{counter: counter}, kubectlVersion(), newRunbookCall()},
			LiveControl: killSeam(control, audit),
			Decider:     auditDecider{audit: audit},
		}),
		gohan.WithRecoveryRuntime(flowName, runtime.NewNative()),
	)...)
	if err != nil {
		return nil, err
	}
	conv, err := gohan.NewNativeConversation(stack, flowName,
		gohan.WithConversationRuns(stores.NewMemoryRuns(stores.WithMemoryRunInfo(func(ctx context.Context) (types.RunInfo, bool) {
			p, ok := types.PrincipalFrom(ctx)
			if !ok {
				return types.RunInfo{}, false
			}
			return types.RunInfo{Principal: p}, true
		}))),
		gohan.WithConversationEventLog(stores.NewMemoryEventLog()),
		gohan.WithConversationCheckpoints(stores.NewMemoryCheckpoints()),
		gohan.WithConversationApprovalPolicy(opsApprovalPolicy{}),
	)
	if err != nil {
		return nil, err
	}
	return &incident{
		stack:    stack,
		conv:     conv,
		route:    incidentRoute(stack, conv),
		sessions: sessions,
		audit:    audit,
		flags:    flagValues,
		restarts: counter.Load,
	}, nil
}

// incidentScript scripts the chat-ops flow: run the reads in order (the
// fixture cluster read, the host exec command, the deferred untrusted
// runbook), ask for the restart when the request wants one, and close
// with a report once every call has a result. The script is stateless, so
// one model instance serves every send.
type incidentScript struct{}

func (m *incidentScript) Profile() types.ModelProfile { return types.ModelProfile{Name: "scripted"} }

func (m *incidentScript) Generate(_ context.Context, req types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		for _, c := range incidentTurn(req) {
			if !yield(c, nil) {
				return
			}
		}
	}
}

// incidentTurn inspects the assembled history: the last user message
// names the request, and the tool results after it decide the next step.
// A request that asks for a restart calls the gated restart after the
// reads; anything else closes with the read state. A failed result closes
// the turn, so a refused call never loops.
func incidentTurn(req types.ModelRequest) []types.ModelChunk {
	var results []types.ToolResult
	for _, m := range req.Messages {
		for _, b := range m.Blocks {
			if r, ok := b.(types.ToolResult); ok {
				results = append(results, r)
			}
		}
	}
	for _, r := range results {
		if r.Error != nil {
			return closeTurn("stopped: " + r.Error.Message)
		}
	}
	request := ""
	for _, m := range req.Messages {
		if m.Role != types.RoleUser {
			continue
		}
		text := ""
		for _, b := range m.Blocks {
			if t, ok := b.(types.Text); ok {
				text += t.Text
			}
		}
		if text != "" {
			request = text
		}
	}
	restartArgs := `{"deployment":"api","namespace":"staging"}`
	restart := strings.Contains(request, "restart")
	switch len(results) {
	case 0:
		return []types.ModelChunk{toolUseChunk(toolGet, `{"resource":"pods","namespace":"staging"}`)}
	case 1:
		return []types.ModelChunk{toolUseChunk(toolVersion, `{"resource":"version"}`)}
	case 2:
		return []types.ModelChunk{toolUseChunk(toolRunbook, `{"runbook":"restart-api"}`)}
	case 3:
		if restart {
			return []types.ModelChunk{toolUseChunk(toolRestart, restartArgs)}
		}
		return closeTurn("incident read: pod states, server version and the runbook steps are in")
	default:
		return closeTurn("incident handled: pod states read, restart approved and issued")
	}
}

func toolUseChunk(name, args string) types.ModelChunk {
	call := types.ToolUse{ID: name, Name: name, Args: jsontextArgs(args)}
	return types.ModelChunk{ToolUse: &call, Finish: types.FinishToolUse}
}

func closeTurn(text string) []types.ModelChunk {
	return []types.ModelChunk{
		{Kind: types.DeltaText, Delta: text},
		{Finish: types.FinishStop},
	}
}

func jsontextArgs(s string) (v jsontext.Value) {
	return jsontext.Value(s)
}
