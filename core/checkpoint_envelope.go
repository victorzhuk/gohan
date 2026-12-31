package gohan

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"time"

	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

const checkpointEnvelopeVersion = 2

type checkpointEnvelope struct {
	Version       int                  `json:"version"`
	Run           types.RunInfo        `json:"run"`
	Generation    uint64               `json:"generation"`
	State         runtime.State        `json:"state"`
	Approvals     []checkpointApproval `json:"approvals,omitempty"`
	Input         *types.InputRequest  `json:"input,omitempty"`
	Budget        *envelopeBudget      `json:"budget,omitempty"`
	TokenWarnings []types.LimitWarning `json:"token_warnings,omitempty"`
	// RowTokens pins the token total the run row recorded at suspend.
	// Presence separates a captured seed, a captured zero included, from
	// a legacy envelope whose resume falls back to the run row.
	RowTokens *int64 `json:"row_tokens,omitempty"`
	// RowCost pins the cost total the run row recorded at suspend.
	// Presence separates a captured seed, a captured zero included, from
	// a legacy envelope whose resume falls back to the run row.
	RowCost *float64 `json:"row_cost,omitempty"`
	// Progress pins the live turn and admitted call ids captured once at
	// suspension. Presence separates a captured snapshot from a legacy
	// envelope whose resume falls back to the run row.
	Progress *envelopeProgress `json:"progress,omitempty"`
}

// envelopeProgress carries the suspension snapshot of the live progress
// state. AdmittedCalls keeps a recorded empty list apart from an absent
// record across the JSON round trip.
type envelopeProgress struct {
	Turn          int      `json:"turn"`
	AdmittedCalls []string `json:"admitted_calls"`
}

// envelopeBudget carries a types.RunBudget across the checkpoint: jsonv2
// has no representation for time.Duration, so the wall clock crosses as
// nanoseconds inside a plain object.
type envelopeBudget types.RunBudget

func (b envelopeBudget) MarshalJSONTo(e *jsontext.Encoder) error {
	w := struct {
		WallClockNanos int64   `json:"wall_clock_nanos"`
		Cost           float64 `json:"cost"`
		Depth          int     `json:"depth"`
	}{WallClockNanos: int64(b.WallClock), Cost: b.Cost, Depth: b.Depth}
	return jsonv2.MarshalEncode(e, w)
}

func (b *envelopeBudget) UnmarshalJSONFrom(d *jsontext.Decoder) error {
	var w struct {
		WallClockNanos int64   `json:"wall_clock_nanos"`
		Cost           float64 `json:"cost"`
		Depth          int     `json:"depth"`
	}
	if err := jsonv2.UnmarshalDecode(d, &w); err != nil {
		return err
	}
	b.WallClock = time.Duration(w.WallClockNanos)
	b.Cost = w.Cost
	b.Depth = w.Depth
	return nil
}

type checkpointApproval struct {
	Call        types.ToolUse          `json:"call"`
	Risk        types.RiskTier         `json:"risk"`
	Fingerprint stores.Fingerprint     `json:"fingerprint"`
	Definition  string                 `json:"definition,omitempty"`
	StepID      string                 `json:"step_id,omitempty"`
	Taints      []types.ArgTaint       `json:"taints,omitempty"`
	Reversible  bool                   `json:"reversible"`
	Eligible    permission.Eligibility `json:"eligible"`
	ApprovedBy  []types.Principal      `json:"approved_by,omitempty"`
}

var envelopeKeys = map[string]bool{
	"version":        true,
	"run":            true,
	"generation":     true,
	"state":          true,
	"approvals":      true,
	"input":          true,
	"budget":         true,
	"token_warnings": true,
	"row_tokens":     true,
	"row_cost":       true,
	"progress":       true,
}

// tokenLimitWarnings filters the warnings a checkpoint persists to the
// token budget's; cost warnings stay a live-drive concern.
func tokenLimitWarnings(ws []types.LimitWarning) []types.LimitWarning {
	var out []types.LimitWarning
	for _, w := range ws {
		if w.Limit == "MaxTotalTokens" {
			out = append(out, w)
		}
	}
	return out
}

func encodeCheckpoint(env checkpointEnvelope) ([]byte, error) {
	env.Version = checkpointEnvelopeVersion
	data, err := jsonv2.Marshal(env)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", types.ErrCheckpointIncompatible, err)
	}
	return data, nil
}

// decodeCheckpoint decodes cp.Data as either a versioned envelope or a
// legacy raw runtime.State, validates its binding against the persisted
// checkpoint, the receiving flow spec and the receiving runtime, and
// returns the envelope plus the resumable state. It is the single decoder
// shared by resume and recovery.
func decodeCheckpoint(cp stores.Checkpoint, rt runtime.Runtime, spec string) (checkpointEnvelope, runtime.State, error) {
	env, st, err := decodeCheckpointBindings(cp, spec)
	if err != nil {
		return env, st, err
	}
	if err := validateCheckpointBackend(env, cp, rt); err != nil {
		return checkpointEnvelope{}, runtime.State{}, err
	}
	return env, st, nil
}

// decodeCheckpointBindings decodes cp.Data as either a versioned envelope
// or a legacy raw runtime.State and validates its binding against the
// persisted checkpoint and the receiving flow spec, before anything
// selects a runtime: the envelope's pinned definition version decides
// which runtime resumes.
func decodeCheckpointBindings(cp stores.Checkpoint, spec string) (checkpointEnvelope, runtime.State, error) {
	if len(bytes.TrimSpace(cp.Data)) == 0 {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: empty checkpoint data", types.ErrCheckpointIncompatible)
	}
	dec := jsontext.NewDecoder(bytes.NewReader(cp.Data))
	if dec.PeekKind() != '{' {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: checkpoint data is not a JSON object", types.ErrCheckpointIncompatible)
	}
	keys, err := readTopLevelKeys(dec)
	if err != nil {
		if errors.Is(err, jsontext.ErrDuplicateName) {
			return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: duplicate object key", types.ErrCheckpointIncompatible)
		}
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: malformed checkpoint data", types.ErrCheckpointIncompatible)
	}
	if dec.PeekKind() != 0 {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: trailing value after checkpoint object", types.ErrCheckpointIncompatible)
	}

	hasEnvelope := false
	for _, k := range keys {
		if envelopeKeys[k] {
			hasEnvelope = true
			break
		}
	}

	if hasEnvelope {
		return decodeEnvelope(cp, spec)
	}
	return decodeLegacyRawState(cp, keys)
}

// validateCheckpointBackend refuses a checkpoint another runtime wrote.
// A legacy raw state without a backend name predates the backend record
// and admits without the name check; a versioned envelope or any real
// backend name validates against the receiving runtime.
func validateCheckpointBackend(env checkpointEnvelope, cp stores.Checkpoint, rt runtime.Runtime) error {
	if env.Version == 0 && cp.Backend == "" {
		return nil
	}
	if rt == nil || cp.Backend != rt.Name() {
		return fmt.Errorf("%w: backend mismatch", types.ErrTokenMismatch)
	}
	return nil
}

func decodeEnvelope(cp stores.Checkpoint, spec string) (checkpointEnvelope, runtime.State, error) {
	var env checkpointEnvelope
	if err := jsonv2.Unmarshal(cp.Data, &env); err != nil {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: malformed envelope: %s", types.ErrCheckpointIncompatible, err)
	}
	if env.Version != 1 && env.Version != checkpointEnvelopeVersion {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: unsupported envelope version %d", types.ErrCheckpointIncompatible, env.Version)
	}
	if env.Run.RunID == "" || env.Run.RunID != cp.RunID {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: run id mismatch", types.ErrCheckpointIncompatible)
	}
	if env.Run.SessionID == "" || env.Run.SessionID != cp.SessionID {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: session id mismatch", types.ErrCheckpointIncompatible)
	}
	if env.Run.Flow == "" || cp.Flow == "" || env.Run.Flow != cp.Flow || cp.Flow != spec {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: flow mismatch", types.ErrTokenMismatch)
	}
	if env.Generation == 0 {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: missing argument generation", types.ErrCheckpointIncompatible)
	}
	if env.State.Turn < 0 || env.State.HistoryVersion < 0 {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: negative turn or history version", types.ErrCheckpointIncompatible)
	}
	if env.Progress != nil && env.Progress.Turn < 0 {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: negative progress turn", types.ErrCheckpointIncompatible)
	}
	if err := validateForeignProgress(env.State.Foreign); err != nil {
		return checkpointEnvelope{}, runtime.State{}, err
	}
	if err := validatePending(env.State.Pending, env.Approvals); err != nil {
		return checkpointEnvelope{}, runtime.State{}, err
	}
	switch env.Version {
	case 1:
		// Version 1 recorded checkpoint-wide approvals and, for native,
		// no reservation or settled-result evidence, so honouring it would
		// fabricate both authority and accounting. Accepted v1 envelopes
		// normalise to version 2 on the next write.
		if cp.Backend == "native" && (cp.Reason == types.HumanApproval || cp.Reason == types.AwaitingBatch) {
			return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: version 1 native %s checkpoint carries no approval evidence", types.ErrCheckpointIncompatible, cp.Reason)
		}
		if len(env.Approvals) > 1 {
			return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: version 1 envelope carries more than one approval", types.ErrCheckpointIncompatible)
		}
		if len(env.Approvals) > 0 && len(env.State.Pending) > 1 {
			return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: version 1 envelope approves one call among several pending", types.ErrCheckpointIncompatible)
		}
	case checkpointEnvelopeVersion:
		// A chained checkpoint carries the reason and payload verbatim
		// while the approvals belong to the level that owns the ask.
		if cp.Backend == "native" && cp.Reason == types.HumanApproval && cp.Child == "" {
			if err := validateNativeApprovalState(env.State, env.Approvals); err != nil {
				return checkpointEnvelope{}, runtime.State{}, err
			}
		}
	}
	return env, env.State, nil
}

// validateNativeApprovalState requires a native approval checkpoint to
// prove its one active ask: a nonempty pending queue, exactly one approval
// matching the head call, and a driver record whose batch covers the ask
// in an unresolved slot.
func validateNativeApprovalState(st runtime.State, approvals []checkpointApproval) error {
	if len(st.Pending) == 0 {
		return fmt.Errorf("%w: native approval checkpoint without a pending call", types.ErrCheckpointIncompatible)
	}
	if len(approvals) != 1 {
		return fmt.Errorf("%w: native approval checkpoint carries %d approvals, want 1", types.ErrCheckpointIncompatible, len(approvals))
	}
	head := st.Pending[0]
	ap := approvals[0].Call
	if ap.ID != head.ID || ap.Name != head.Name || !bytes.Equal(ap.Args, head.Args) {
		return fmt.Errorf("%w: approval does not match the pending head call", types.ErrCheckpointIncompatible)
	}
	b, err := decodeNativeBackend(st)
	if err != nil {
		return err
	}
	if b.Driver == nil {
		return fmt.Errorf("%w: native approval checkpoint without a driver record", types.ErrCheckpointIncompatible)
	}
	return validateNativeContinuation(b.Driver, st.Pending)
}

func validatePending(pending []types.ToolUse, approvals []checkpointApproval) error {
	seen := map[string]bool{}
	for _, call := range pending {
		if call.ID == "" || call.Name == "" || len(call.Args) == 0 {
			return fmt.Errorf("%w: pending call missing id, name or arguments", types.ErrCheckpointIncompatible)
		}
		if seen[call.ID] {
			return fmt.Errorf("%w: duplicate pending call id %q", types.ErrCheckpointIncompatible, call.ID)
		}
		seen[call.ID] = true
	}
	approvedIDs := map[string]bool{}
	for _, ap := range approvals {
		if ap.Call.ID == "" || !seen[ap.Call.ID] {
			return fmt.Errorf("%w: approval without a matching pending call", types.ErrCheckpointIncompatible)
		}
		if approvedIDs[ap.Call.ID] {
			return fmt.Errorf("%w: duplicate approval for call %q", types.ErrCheckpointIncompatible, ap.Call.ID)
		}
		approvedIDs[ap.Call.ID] = true
	}
	return nil
}

func decodeLegacyRawState(cp stores.Checkpoint, keys []string) (checkpointEnvelope, runtime.State, error) {
	known := map[string]bool{
		"Turn":           true,
		"HistoryVersion": true,
		"Pending":        true,
		"ActiveTools":    true,
		"Flags":          true,
		"Usage":          true,
		"Calibration":    true,
		"Backend":        true,
	}
	isState := false
	for _, k := range keys {
		if known[k] {
			isState = true
			break
		}
	}
	if !isState {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: unrecognized checkpoint format", types.ErrCheckpointIncompatible)
	}
	if cp.Reason == types.HumanApproval {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: legacy raw state cannot prove the approval request", types.ErrCheckpointIncompatible)
	}
	if cp.RunID == "" || cp.SessionID == "" {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: legacy raw state without a persisted run identity", types.ErrCheckpointIncompatible)
	}
	var st runtime.State
	if err := jsonv2.Unmarshal(cp.Data, &st); err != nil {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: malformed legacy state: %s", types.ErrCheckpointIncompatible, err)
	}
	if st.Turn < 0 || st.HistoryVersion < 0 {
		return checkpointEnvelope{}, runtime.State{}, fmt.Errorf("%w: negative turn or history version", types.ErrCheckpointIncompatible)
	}
	if err := validatePending(st.Pending, nil); err != nil {
		return checkpointEnvelope{}, runtime.State{}, err
	}
	return checkpointEnvelope{}, st, nil
}

func readTopLevelKeys(dec *jsontext.Decoder) ([]string, error) {
	if _, err := dec.ReadToken(); err != nil {
		return nil, err
	}
	var keys []string
	for {
		if dec.PeekKind() == '}' {
			if _, err := dec.ReadToken(); err != nil {
				return nil, err
			}
			return keys, nil
		}
		tok, err := dec.ReadToken()
		if err != nil {
			return nil, err
		}
		if tok.Kind() != '"' {
			return nil, fmt.Errorf("expected object name")
		}
		name := tok.String()
		for _, k := range keys {
			if k == name {
				return nil, jsontext.ErrDuplicateName
			}
		}
		keys = append(keys, name)
		if err := dec.SkipValue(); err != nil {
			return nil, err
		}
	}
}
