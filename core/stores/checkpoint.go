package stores

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// ApprovalVerdict records what an approver decided about a pending call.
//
// The zero value is VerdictApprove, so an undecided ResumeInput reads as
// an approval: a transport that leaves the verdict unset carries
// VerdictApprove with no approver behind it. Continue carries
// VerdictContinue, which cannot decide a HumanApproval checkpoint. Every
// consumer that releases an approval-gated call or records approval
// receipts must still require a decided input — an approver, arguments,
// delivery data or a non-empty reason — before trusting the verdict. A
// future version may move the zero to an explicit undecided member.
type ApprovalVerdict int

const (
	VerdictApprove ApprovalVerdict = iota
	VerdictReject
	VerdictEdit
	VerdictContinue
)

// ResumeInput is the decision a Resume delivers to a suspended run. The
// approver is set by the harness from the verified transport principal;
// callers never supply it.
type ResumeInput struct {
	Approver *types.Principal
	Verdict  ApprovalVerdict
	// ScopeTTL is the lifetime the approver asked for the session grant
	// when the verdict approves with scope. The grant store's policy caps
	// it; the gate derives the expiry from the approval instant, never
	// from the request's own expiry.
	ScopeTTL time.Duration
	Args     json.RawMessage
	Data     json.RawMessage
	Reason   string
}

// WorkspaceRef is the shared sandbox vocabulary aliased here because the
// Checkpoints port carries it.
type WorkspaceRef = types.WorkspaceRef

// Checkpoint is everything a suspended run needs to resume on any pod.
// Originator is a Principal by type, so it cannot carry the caller's
// credential: the token stays in ctx and is re-issued on resume.
type Checkpoint struct {
	RunID string
	// SchemaVersion is the one recorded exception to "domain types carry no
	// schema metadata": the envelope raises it, PlanResume refuses a newer
	// shape through it, and checkpointEqual compares it normalised (zero
	// reads as the current version). Store-owned: the store stamps it.
	SchemaVersion  SchemaVersion
	SessionID      string
	Flow           string
	Backend        string
	BackendVersion string
	Reason         types.SuspendReason
	Originator     types.Principal
	Data           []byte
	Child          types.ResumeToken
	Workspace      WorkspaceRef
	// WorkspaceGeneration is the snapshot generation the workspace ref was
	// published under. A checkpoint written before the field existed reads
	// zero, which is older than every stored generation.
	WorkspaceGeneration int64
	ExpiresAt           time.Time
	// Token is the suspension token the record was discovered under.
	// Discovery fills it; a stored checkpoint never names its own token.
	Token types.ResumeToken
}

type CheckpointResumer interface {
	Peek(ctx context.Context, t types.ResumeToken) (Checkpoint, error)
	ConsumeIf(ctx context.Context, t types.ResumeToken, expected Checkpoint, in ResumeInput) (Checkpoint, error)
	UpdatePending(ctx context.Context, t types.ResumeToken, expected, next Checkpoint) error
}

type ResumeReadyLister interface {
	ResumeReady(ctx context.Context, limit int) ([]Checkpoint, error)
}

// CheckpointRuns is the optional token-fenced resume surface on Runs: it
// lets a caller verify the run's current suspension before a lease is
// minted, so an old token can never revive a newer suspension. Discovered
// by type assertion, like PreemptedLister.
type CheckpointRuns interface {
	SuspensionToken(context.Context, string) (types.ResumeToken, error)
	ResumingCheckpoint(context.Context, string, types.ResumeToken, time.Duration) (Lease, error)
}

// ErrCheckpointNotFound reports that no checkpoint waits for the named run:
// a read failure is returned as-is, an absent checkpoint wrapped.
var ErrCheckpointNotFound = errors.New("gohan: no checkpoint for run")

// Checkpoints stores suspension checkpoints keyed by single-use resume
// tokens. Consume is atomic: the second caller gets types.ErrTokenConsumed.
type Checkpoints interface {
	Put(ctx context.Context, cp Checkpoint) (types.ResumeToken, error)
	Consume(ctx context.Context, t types.ResumeToken, in ResumeInput) (Checkpoint, error)
	PendingInput(ctx context.Context, runID string) (Checkpoint, ResumeInput, error)
}
