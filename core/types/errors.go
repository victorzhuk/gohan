package types

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Sentinel errors, one per capability spec. Messages are the spec's exact
// strings; the error catalog in messages/spec.md maps each to a Problem code.

var (
	// flow
	ErrNoPrincipal      = errors.New("gohan: no principal in context")
	ErrEmptyHistory     = errors.New("gohan: session has no messages")
	ErrSessionHandedOff = errors.New("gohan: session is under human control")

	// identity
	ErrSessionForbidden = errors.New("gohan: principal may not access this session")
	ErrResumeInsideRun  = errors.New("gohan: resume called from inside a run")

	// redaction
	ErrErasureUnsupported = errors.New("gohan: store cannot erase subject data")

	// permission
	ErrApproverNotEligible = errors.New("gohan: principal may not approve this request")

	// runtime
	ErrShuttingDown       = errors.New("gohan: stack is shutting down")
	ErrShutdownIncomplete = errors.New("gohan: shutdown deadline passed with runs in flight")

	// streams
	ErrTerminalEventMissing = errors.New("gohan: run ended without a terminal event")

	// stores
	ErrSessionIndexRequired   = errors.New("gohan: session listing needs a SessionIndex")
	ErrSchemaTooOld           = errors.New("gohan: postgres schema older than this release supports")
	ErrSchemaTooNew           = errors.New("gohan: record version newer than the schema registry")
	ErrPartitionMissing       = errors.New("gohan: no partition for this row's time")
	ErrRunActive              = errors.New("gohan: session has an active run lease")
	ErrRunNotActive           = errors.New("gohan: session has no active run")
	ErrSessionHeld            = errors.New("gohan: session is under legal hold")
	ErrMailboxFull            = errors.New("gohan: run mailbox is full")
	ErrSignalsPending         = errors.New("gohan: steer signals arrived after the last drain")
	ErrOperationExists        = errors.New("gohan: operation id already recorded")
	ErrCheckpointIncompatible = errors.New("gohan: checkpoint schema or backend version incompatible")
	ErrVersionConflict        = errors.New("gohan: append with a stale version")

	// structured-output
	ErrStructuredOutput = errors.New("gohan: model output failed schema validation")

	// suspension
	ErrTokenConsumed  = errors.New("gohan: resume token already consumed")
	ErrTokenExpired   = errors.New("gohan: resume token expired")
	ErrTokenMismatch  = errors.New("gohan: resume token belongs to another flow or runtime")
	ErrInputInvalid   = errors.New("gohan: delivered input does not match the requested schema")
	ErrNotSuspendable = errors.New("gohan: this flow cannot suspend or resume")

	// tools
	ErrEgressPolicyRequired = errors.New("gohan: tool reaches the network without an EgressPolicy")
	ErrToolName             = errors.New("gohan: tool name must match ^[a-z][a-z0-9_]{0,63}$")
	ErrToolDescription      = errors.New("gohan: tool description carries an instruction directive")
	ErrVerifyAuditUnbound   = errors.New("gohan: verify audit log is not bound")
	ErrForeignCallID        = errors.New("gohan: foreign tool call carries no call id")

	// model
	ErrNoProviderKey    = errors.New("gohan: no provider key for this tenant and profile")
	ErrNoTokenEstimator = errors.New("gohan: no token estimator configured")

	// working-state
	ErrMemoryStoreRequired = errors.New("gohan: subject memory needs a MemoryStore")
	ErrMemoryWriteInvalid  = errors.New("gohan: memory value does not match the schema")

	// sandbox: no partial listing answers a list_files call
	ErrWorkspaceListingRequired = errors.New("gohan: workspace does not support listing")
	// sandbox: the per-session call path lands with the resume change
	ErrPerSessionUnsupported = errors.New("gohan: sandbox per-session lifecycle is not supported yet")

	// languages
	ErrLangNotAdmitted = errors.New("gohan: language not admitted as an expression language")
)

// UnknownOutcomeError reports a sandbox mutation whose durable publication
// failed after the body may already have mutated the workspace: the call
// settles as an explicit unknown result, not as a failure.
type UnknownOutcomeError struct {
	Message string
}

func (e UnknownOutcomeError) Error() string {
	return "gohan: outcome unknown: " + e.Message
}

type ResumeToken string

type SuspendReason string

const (
	HumanApproval    SuspendReason = "human_approval"
	AwaitingExternal SuspendReason = "awaiting_external"
	AwaitingBatch    SuspendReason = "awaiting_batch"
	AwaitingTool     SuspendReason = "awaiting_tool"
	AwaitingControl  SuspendReason = "awaiting_control"
	AwaitingInput    SuspendReason = "awaiting_input"
	Scheduled        SuspendReason = "scheduled"
	Preempted        SuspendReason = "preempted"
	HumanHandoff     SuspendReason = "human_handoff"
)

// SuspendError never crosses a transport: it is the harness-internal
// suspension signal (catalog waiver).
type SuspendError struct {
	Token   ResumeToken
	Reason  SuspendReason
	Payload any
	WakeAt  time.Time
	Step    *StepApproval
}

func (e *SuspendError) Error() string {
	return "gohan: run suspended: " + string(e.Reason)
}

// HandoffContext carries the reason a model handed the conversation to a
// human. Fields are free-form key/value detail the model supplied.
type HandoffContext struct {
	Reason string
	Skill  string
	Fields map[string]string
}

// HandoffError is the terminal control error the request_human tool
// returns: the run ends Done with StopHandedOff and no resume token.
type HandoffError struct {
	Context HandoffContext
}

func (e *HandoffError) Error() string {
	return "gohan: run handed off: " + e.Context.Reason
}

type GuardStage int

const (
	StageInput GuardStage = iota
	StageToolResult
	StageContext
	StageOutput
	StageProvider
)

// GuardBlockedError is the error a guard consultation fails closed with.
// Err is the optional guard error that caused the block.
type GuardBlockedError struct {
	Stage    GuardStage
	Reason   string
	Fallback Message
	Err      error
}

func (e *GuardBlockedError) Unwrap() error { return e.Err }

func (e *GuardBlockedError) Error() string {
	return "gohan: guard blocked " + stageName(e.Stage) + ": " + e.Reason
}

type AbortError struct {
	Reason string
}

// ErrBatchOverrun reports a batch whose reservation exceeds MaxToolCalls.
// The run aborts with nothing executed.
var ErrBatchOverrun = errors.New("gohan: tool batch exceeds MaxToolCalls")

func (e *AbortError) Error() string { return "gohan: run aborted: " + e.Reason }

type LimitExceededError struct {
	Limit string
	Value float64
}

func (e *LimitExceededError) Error() string {
	return fmt.Sprintf("gohan: limit %s exceeded (%g)", e.Limit, e.Value)
}

type UncertainOutcomeError struct {
	Out       any
	Uncertain []CallKey
}

func (e *UncertainOutcomeError) Error() string {
	return "gohan: call outcome uncertain; verify before retrying"
}

type PartialError struct {
	Results []any
	Errors  []error
}

func (e *PartialError) Error() string {
	return fmt.Sprintf("gohan: %d of %d subflow branches failed", len(e.Errors), len(e.Errors)+len(e.Results))
}

type StepError struct {
	Step string
	Err  error
}

func (e *StepError) Error() string {
	if e.Err != nil {
		return "gohan: step " + e.Step + ": " + e.Err.Error()
	}
	return "gohan: step " + e.Step + " failed"
}

func (e *StepError) Unwrap() error { return e.Err }

type ErrorClass int

const (
	ClassRateLimited ErrorClass = iota + 1
	ClassTransient
	ClassContextOverflow
	ClassContentPolicy
	ClassDeprecated
	ClassAuth
	ClassPermanent
	ClassVersionDrift
)

type ModelError struct {
	Class      ErrorClass
	Provider   string
	Status     int
	Code       string
	RetryAfter time.Duration
	Err        error
}

func (e *ModelError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("gohan: model error from %s: %v", e.Provider, e.Err)
	}
	return fmt.Sprintf("gohan: model error from %s (class %d, status %d)", e.Provider, e.Class, e.Status)
}

func (e *ModelError) Unwrap() error { return e.Err }

// Retryable reports whether the class can succeed unchanged on a retry:
// true for ClassRateLimited and ClassTransient only. It is not the route
// failover table; ClassVersionDrift fails a call over to another endpoint
// without being retryable.
func (e *ModelError) Retryable() bool {
	return e.Class == ClassRateLimited || e.Class == ClassTransient
}

// ParseRetryAfter reads the Retry-After header as positive delay seconds or
// as a future HTTP date measured from now. It reports false for an absent,
// malformed, nonpositive or expired value and for a delay that overflows a
// time.Duration.
func ParseRetryAfter(h http.Header, now time.Time) (time.Duration, bool) {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.ParseInt(v, 10, 64); err == nil {
		if secs <= 0 || secs > int64(math.MaxInt64/time.Second) {
			return 0, false
		}
		return time.Duration(secs) * time.Second, true
	}
	when, err := http.ParseTime(v)
	if err != nil {
		return 0, false
	}
	d := when.Sub(now)
	if d <= 0 || d == math.MaxInt64 {
		return 0, false
	}
	return d, true
}

type ErrManifestDrift struct{ Tool string }

func (e ErrManifestDrift) Error() string {
	return "gohan: tool manifest drift for " + e.Tool
}

type ErrToolCollision struct {
	Name    string
	Sources []string
}

func (e ErrToolCollision) Error() string {
	return "gohan: tool name collision for " + e.Name
}

type ErrToolSetDrift struct {
	Missing, Extra []string
}

type ErrExtraGovernedKey struct{ Key string }

func (e ErrExtraGovernedKey) Error() string {
	return "gohan: model extra overrides governed field " + e.Key
}

func (e ErrToolSetDrift) Error() string {
	return "gohan: tool set drifted from the recorded manifest"
}

type ErrEgressClientRequired struct{ Name string }

func (e ErrEgressClientRequired) Error() string {
	return "gohan: tool " + e.Name + " declares an egress policy but no egress client is configured"
}

type ErrTaintTrifecta struct {
	Flow        string
	Exfil       bool
	PrivateRead bool
	Untrusted   bool
}

func (e ErrTaintTrifecta) Error() string {
	return fmt.Sprintf(
		"gohan: flow %q requires a taint policy (exfil=%t, private_read=%t, untrusted=%t)",
		e.Flow,
		e.Exfil,
		e.PrivateRead,
		e.Untrusted,
	)
}
