package permission

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// ExpiryAction says what happens to a pending approval whose token runs out.
type ExpiryAction int

const (
	RejectOnExpiry ExpiryAction = iota
	EscalateOnExpiry
)

// ApprovalPolicy is the per-risk-tier rule evaluated inside Resume before an
// approval is accepted. MaxPending caps the approvals one subject and tenant
// may hold at once; zero leaves the cap to std/permission, which supplies
// the default of 20.
type ApprovalPolicy struct {
	Scope                  string
	SeparateFromOriginator bool
	Quorum                 int
	Escalation             []string
	MaxPending             int
}

// Eligibility is the resolved set of subjects that may grant one request.
type Eligibility struct {
	Scopes          []string
	ExcludeSubjects []string
	Quorum          int
}

// ApprovedVia records how an approval was granted when a principal acts for
// another subject through token exchange.
type ApprovedVia struct {
	Scope     string
	Policy    types.RiskTier
	ActingFor string
}

// ErrApproverNotEligible reports a principal that may not approve a request.
// The sentinel's home is the floor (types), so errors.Is matches the same
// error whichever package declares the reference.
var ErrApproverNotEligible = types.ErrApproverNotEligible

// ApprovalPolicySource resolves the policy a request is judged by. The
// consumer owns the interface; assembly supplies the implementation. The
// policy is resolved when a request is created and again before an
// approval or edit is accepted. An error never grants permission.
type ApprovalPolicySource interface {
	ApprovalPolicy(ctx context.Context, risk types.RiskTier, tool string, reversible bool) (ApprovalPolicy, error)
}

// Grant is the stored permission one approval produced: a call of tool
// with this fingerprint by subject skips the gate until ExpiresAt.
type Grant struct {
	Tool        string
	Fingerprint stores.Fingerprint
	Subject     string
	Approver    string
	ExpiresAt   time.Time
}

// GrantStore keeps session grants. The key is the session id, the tool
// name, the call fingerprint and the verified approving subject. Grants
// live inside one session only; a fork or a new session starts empty.
type GrantStore interface {
	Put(ctx context.Context, sessionID string, g Grant) error
	Find(ctx context.Context, sessionID, tool string, fp stores.Fingerprint, subject string) (Grant, bool, error)
}

// GrantEraser is the optional erasure surface a GrantStore may implement:
// EraseSessions deletes every grant held for the given session ids and
// returns how many grants it removed, so a subject erasure can reach
// stores that keep grants after their sessions are gone.
type GrantEraser interface {
	EraseSessions(ctx context.Context, sessionIDs []string) (int, error)
}

// ErrGrantRefused reports a scoped approval that produced no grant. The
// sentinel's home is this package; std/permission.ErrGrantRefused is the
// same value, so errors.Is matches whichever package the caller names.
var ErrGrantRefused = errors.New("gohan: grant refused")

// ApprovalRequest is the payload a suspended call carries.
type ApprovalRequest struct {
	Tool         types.ToolSpec
	Call         types.ToolUse
	Definition   string
	StepID       string
	Fingerprint  stores.Fingerprint
	Risk         types.RiskTier
	Reversible   bool
	ReadBack     string
	ArgOrigins   map[string]types.Origin
	DiffFromLast json.RawMessage
	Consequence  string
	ExpiresAt    time.Time
	OnExpiry     ExpiryAction
	Eligible     Eligibility
}

// NewApprovalRequest builds the suspension payload for one invocation.
// lastApproved carries the previous approved call's arguments for the same
// tool in the session, or nil on the first call. expires is judged by the
// caller's clock.
func NewApprovalRequest(inv *ToolInvocation, lastApproved jsontext.Value, expires time.Time) ApprovalRequest {
	var definition, stepID string
	if inv.Step != nil {
		definition, stepID = inv.Step.Definition, inv.Step.Step
	}
	return ApprovalRequest{
		Tool:         inv.Spec,
		Call:         inv.Call,
		Definition:   definition,
		StepID:       stepID,
		Risk:         inv.Spec.Risk,
		ReadBack:     inv.Spec.ReadBack,
		ArgOrigins:   ArgOrigins(inv.Call.Args, inv.Taints),
		DiffFromLast: diffFromLast(lastApproved, inv.Call.Args),
		ExpiresAt:    expires,
	}
}

// CheckEligibility reports whether the approver may grant req. It reads only
// its inputs and returns before any store or token state changes, so a
// refused approval leaves a pending token usable for an eligible approver.
func CheckEligibility(req ApprovalRequest, approver types.Principal) error {
	for _, s := range req.Eligible.Scopes {
		if !slices.Contains(approver.Scopes, s) {
			return fmt.Errorf("%w: missing scope %q", ErrApproverNotEligible, s)
		}
	}
	if slices.Contains(req.Eligible.ExcludeSubjects, approver.Subject) {
		return fmt.Errorf("%w: subject %q is excluded", ErrApproverNotEligible, approver.Subject)
	}
	return nil
}

// ArgOrigins names where each top-level argument came from: model inference
// unless a taint matched the argument against untrusted session content.
func ArgOrigins(args jsontext.Value, taints []types.ArgTaint) map[string]types.Origin {
	origins := map[string]types.Origin{}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(args, &fields); err != nil || fields == nil {
		origins[""] = types.Origin{Kind: types.OriginModel}
		return origins
	}
	for k := range fields {
		origins[k] = types.Origin{Kind: types.OriginModel}
	}
	for _, t := range taints {
		if _, ok := origins[t.Arg]; ok && len(t.Origins) > 0 {
			origins[t.Arg] = t.Origins[0]
		}
	}
	return origins
}

// diffDelta is one changed argument: its previous and its new value.
type diffDelta struct {
	From any `json:"from"`
	To   any `json:"to"`
}

// argsDiff is the shape DiffFromLast renders; empty sections are omitted and
// object keys are sorted.
type argsDiff struct {
	Added   map[string]any       `json:"added,omitempty"`
	Removed []string             `json:"removed,omitempty"`
	Changed map[string]diffDelta `json:"changed,omitempty"`
}

// diffFromLast compares the two calls' arguments and renders the change as
// canonical JSON. Numbers compare by their exact value and render as the
// raw tokens each call carried, so equivalent decimal spellings count as
// equal while no float64 rounding decides the comparison. Equal or missing
// predecessors yield nil.
func diffFromLast(prev, cur jsontext.Value) json.RawMessage {
	prevArgs, hasPrev := decodeExactArgs(prev)
	curArgs, hasCur := decodeExactArgs(cur)
	if !hasPrev || !hasCur {
		return nil
	}

	d := argsDiff{}
	for k, v := range curArgs {
		before, ok := prevArgs[k]
		if !ok {
			if d.Added == nil {
				d.Added = map[string]any{}
			}
			d.Added[k] = v
			continue
		}
		if !exactEqual(before, v) {
			if d.Changed == nil {
				d.Changed = map[string]diffDelta{}
			}
			d.Changed[k] = diffDelta{From: before, To: v}
		}
	}
	for k := range prevArgs {
		if _, ok := curArgs[k]; !ok {
			d.Removed = append(d.Removed, k)
		}
	}
	slices.Sort(d.Removed)

	if d.Added == nil && d.Changed == nil && len(d.Removed) == 0 {
		return nil
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return nil
	}
	return raw
}

func decodeExactArgs(v jsontext.Value) (map[string]any, bool) {
	dec := json.NewDecoder(bytes.NewReader([]byte(v)))
	dec.UseNumber()
	var args map[string]any
	if err := dec.Decode(&args); err != nil || args == nil {
		return nil, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return args, true
}

func exactEqual(a, b any) bool {
	ab, errA := json.Marshal(a)
	bb, errB := json.Marshal(b)
	if errA != nil || errB != nil {
		return false
	}
	if bytes.Equal(ab, bb) {
		return true
	}
	ac, errC := types.CanonicalJSONValue(ab)
	bc, errD := types.CanonicalJSONValue(bb)
	return errC == nil && errD == nil && bytes.Equal(ac, bc)
}
