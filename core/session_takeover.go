package gohan

import (
	"context"
	"errors"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// SessionControlWriter is the optional per-session control write on a
// session log. A log without it refuses takeover and hand-back, since the
// control state would drift from the store the operator queue reads.
type SessionControlWriter interface {
	SetControl(ctx context.Context, sessionID string, control stores.SessionControl) error
}

// ApprovalExpirer resolves one pending human-approval token. The expiry
// queue lives above core; it is injected per call, never imported.
type ApprovalExpirer interface {
	Expire(token types.ResumeToken) bool
}

type approvalExpiryCtxKey struct{}

// WithApprovalExpiry binds the expirer TakeOver resolves pending approval
// tokens against.
func WithApprovalExpiry(ctx context.Context, e ApprovalExpirer) context.Context {
	return context.WithValue(ctx, approvalExpiryCtxKey{}, e)
}

func approvalExpiryFrom(ctx context.Context) (ApprovalExpirer, bool) {
	e, ok := ctx.Value(approvalExpiryCtxKey{}).(ApprovalExpirer)
	return e, ok
}

type decisionAuditCtxKey struct{}

// WithDecisionAudit binds the audit trail the control transitions record
// into. Only the harness holds the audit log, so it travels in context.
func WithDecisionAudit(ctx context.Context, a stores.AuditLog) context.Context {
	return context.WithValue(ctx, decisionAuditCtxKey{}, a)
}

func decisionAuditFrom(ctx context.Context) (stores.AuditLog, bool) {
	a, ok := ctx.Value(decisionAuditCtxKey{}).(stores.AuditLog)
	return a, ok
}

// AuditLogFrom returns the audit log bound to ctx.
func AuditLogFrom(ctx context.Context) (stores.AuditLog, bool) {
	return decisionAuditFrom(ctx)
}

var (
	errControlWriterMissing = errors.New("gohan: session log does not support control writes")
	errControlReaderMissing = errors.New("gohan: session log does not support control reads")
	errApprovalExpiryNeeded = errors.New("gohan: takeover of a pending approval needs an expiry binding")
)

// Audit kinds and decisions for the control transitions; the floor names
// none, because the transitions are the conversation's own vocabulary.
const (
	auditHandoffAccepted stores.AuditKind = "handoff_accepted"
	auditOperatorMessage stores.AuditKind = "operator_message"
	auditHandback        stores.AuditKind = "handoff_completed"
	auditHandoffRequest  stores.AuditKind = "handoff_requested"

	decisionControlHuman = "control_human"
	decisionControlAgent = "control_agent"

	decisionControlHandoffRequested = "control_handoff_requested"
)

// requireControlSeam refuses takeover before any store read: the control
// write would otherwise fail after earlier effects already landed, and
// the port-less log must leak nothing before the seam refuses.
func (c *conversation) requireControlSeam() error {
	if _, ok := c.log.(SessionControlWriter); !ok {
		return errControlWriterMissing
	}
	if _, ok := c.log.(SessionControlReader); !ok {
		return errControlReaderMissing
	}
	return nil
}

// TakeOver pauses the agent: control moves to the operator, the live run
// is cancelled at its next safe point, a pending human-approval token is
// expired with the handoff verdict and the transition lands in the audit
// trail under the operator's subject. Refusals that read no store come
// first, then authorization, then the effects. The control write is the
// commit point: a failure before it changes nothing but the audit record,
// and a failure after it leaves every earlier effect standing, so a
// repeated TakeOver re-applies the remaining effects. A lease inspection
// error from the wait propagates the same way.
func (c *conversation) TakeOver(ctx context.Context, sessionID string, token types.ResumeToken, operator types.Principal) error {
	if operator.Subject == "" {
		return types.ErrNoPrincipal
	}
	if err := c.requireControlSeam(); err != nil {
		return err
	}
	exp, hasExpiry := approvalExpiryFrom(ctx)
	if token != "" && !hasExpiry {
		return errApprovalExpiryNeeded
	}
	if err := c.checkControlOperator(ctx, sessionID, operator); err != nil {
		return err
	}
	run, live := c.find(ctx, sessionID)
	if err := c.auditControl(ctx, sessionID, run.RunID, operator, auditHandoffAccepted, decisionControlHuman); err != nil {
		return err
	}
	if err := c.setControl(ctx, sessionID, stores.ControlHuman); err != nil {
		return err
	}
	if live {
		if err := c.runs.Signal(ctx, run.RunID, stores.Signal{Kind: stores.SignalCancel}); err != nil {
			return err
		}
	}
	if token != "" {
		exp.Expire(token)
	}
	if live {
		if err := c.waitForStop(ctx, sessionID); err != nil {
			return err
		}
	}
	return nil
}

// HandBack returns control to the agent: it moves the stored control state
// back to ControlAgent and audits the transition. The operator turns already
// sit in history under OriginOperator and are never rewritten here; request
// shaping is what fences them for the model.
func (c *conversation) HandBack(ctx context.Context, sessionID string, operator types.Principal) error {
	if operator.Subject == "" {
		return types.ErrNoPrincipal
	}
	if err := c.checkControlOperator(ctx, sessionID, operator); err != nil {
		return err
	}
	// The record precedes the write: a refused hand-back leaves no
	// committed transition without its audit entry.
	if err := c.auditControl(ctx, sessionID, "", operator, auditHandback, decisionControlAgent); err != nil {
		return err
	}
	return c.setControl(ctx, sessionID, stores.ControlAgent)
}

// OperatorSend appends the operator's message as an assistant turn with
// OriginOperator and returns it to attached clients. No model call is
// made: the agent is paused under human control.
func (c *conversation) OperatorSend(ctx context.Context, sessionID string, operator types.Principal, msg Message) (Event, error) {
	if operator.Subject == "" {
		return nil, types.ErrNoPrincipal
	}
	if err := c.checkControlOperator(ctx, sessionID, operator); err != nil {
		return nil, err
	}
	if err := rejectReservedMeta([]types.Message{msg}); err != nil {
		return nil, err
	}
	msg.Role = types.RoleAssistant
	msg.Blocks = operatorBlocks(msg.Blocks, operator.Subject)
	h, err := c.load(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	run, _ := c.find(ctx, sessionID)
	// The record precedes the append: a failed append leaves a retry that
	// cannot duplicate the operator turn behind a duplicate record.
	if err := c.auditControl(ctx, sessionID, run.RunID, operator, auditOperatorMessage, decisionControlHuman); err != nil {
		return nil, err
	}
	appended := []types.Message{msg}
	if _, aerr := c.log.Append(ctx, sessionID, h.Version, appended...); aerr != nil {
		return nil, aerr
	}
	return AssistantMessage{Message: appended[0], MessageID: appended[0].ID, Operator: true}, nil
}

// operatorBlocks stamps every origin-bearing block with OriginOperator.
// Blob carries no origin, so it passes through untouched.
func operatorBlocks(blocks []Block, subject string) []Block {
	origin := types.Origin{Kind: types.OriginOperator, Name: subject}
	out := make([]Block, len(blocks))
	for i, b := range blocks {
		switch v := b.(type) {
		case types.Text:
			v.Origin = origin
			out[i] = v
		case types.Reasoning:
			v.Origin = origin
			out[i] = v
		case types.Image:
			v.Origin = origin
			out[i] = v
		default:
			out[i] = b
		}
	}
	return out
}

func (c *conversation) setControl(ctx context.Context, sessionID string, control stores.SessionControl) error {
	w, ok := c.log.(SessionControlWriter)
	if !ok {
		return errControlWriterMissing
	}
	return w.SetControl(ctx, sessionID, control)
}

// auditControl appends the transition record before the caller's first
// effect. The decision audit bound in ctx wins; a stack with an audit log
// records the transition without a binding, and with neither there is no
// record. A nil `a` here is an untyped nil binding only: a typed nil
// binding is the caller's own sink choice, as in tool_call.
func (c *conversation) auditControl(ctx context.Context, sessionID, runID string, operator types.Principal, kind stores.AuditKind, decision string) error {
	a, _ := decisionAuditFrom(ctx)
	if a == nil && c.stack != nil {
		a = c.stack.stores.Audit
	}
	if a == nil {
		return nil
	}
	return a.Append(ctx, stores.AuditRecord{
		Kind:      kind,
		SessionID: sessionID,
		RunID:     runID,
		Tenant:    operator.Tenant,
		Approver:  operator.Subject,
		Decision:  decision,
	})
}

// waitForStop blocks until the runs store releases the session's lease or
// the lease TTL elapses, mirroring Cancel's bounded wait. A lease
// inspection error propagates to the takeover caller.
func (c *conversation) waitForStop(ctx context.Context, sessionID string) error {
	return waitLeaseDrop(ctx, c.runs, sessionID)
}

// SessionController is the operator control surface of a conversation.
// Transports discover it by type assertion on Conversation.
type SessionController interface {
	TakeOver(ctx context.Context, sessionID string, token types.ResumeToken, operator types.Principal) error
	HandBack(ctx context.Context, sessionID string, operator types.Principal) error
	OperatorSend(ctx context.Context, sessionID string, operator types.Principal, msg Message) (Event, error)
}

var _ SessionController = (*conversation)(nil)
