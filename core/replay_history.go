package gohan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	jsonv2 "encoding/json/v2"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Reserved session-history metadata written by the runtime and the resume
// settlement path. Incoming messages carrying either key are refused by
// rejectReservedMeta.
const (
	metaRuntimeRun       = "gohan.runtime.run"
	metaResumeSettlement = "gohan.resume.settlement"
)

// resumeSettlementVersion keeps persisted settlement scopes decodable
// while the record shape moves on.
const resumeSettlementVersion = 1

// resumeSettlement pins one resume settlement to the checkpoint snapshot
// that authorized it. RunID keeps results from another run out, and
// Snapshot is the stable fingerprint of the persisted checkpoint bytes.
type resumeSettlement struct {
	Version  int    `json:"version"`
	RunID    string `json:"run_id"`
	Snapshot string `json:"snapshot"`
}

func (s resumeSettlement) valid() bool {
	return s.Version == resumeSettlementVersion && s.RunID != "" && s.Snapshot != ""
}

func checkpointSnapshotFingerprint(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// resumeSettlementFor derives the settlement identity of cp: a checkpoint
// without snapshot bytes or without a run id matches no scoped result.
func resumeSettlementFor(cp stores.Checkpoint) (resumeSettlement, bool) {
	if cp.RunID == "" || len(cp.Data) == 0 {
		return resumeSettlement{}, false
	}
	return resumeSettlement{
		Version:  resumeSettlementVersion,
		RunID:    cp.RunID,
		Snapshot: checkpointSnapshotFingerprint(cp.Data),
	}, true
}

type resumeSettlementKey struct{}

// withResumeSettlement binds the settlement identity of cp to ctx so the
// resume writers stamp their result messages with it. A checkpoint without
// snapshot bytes clears any inherited settlement.
func withResumeSettlement(ctx context.Context, cp stores.Checkpoint) context.Context {
	scope, _ := resumeSettlementFor(cp)
	return context.WithValue(ctx, resumeSettlementKey{}, scope)
}

func resumeSettlementFrom(ctx context.Context) (resumeSettlement, bool) {
	scope, ok := ctx.Value(resumeSettlementKey{}).(resumeSettlement)
	if !ok || !scope.valid() {
		return resumeSettlement{}, false
	}
	return scope, true
}

// stampMeta returns msg with key set to value, copying caller-owned Meta
// so the original message keeps its metadata map untouched.
func stampMeta(msg types.Message, key string, value any) types.Message {
	meta := make(map[string]any, len(msg.Meta)+1)
	for k, v := range msg.Meta {
		meta[k] = v
	}
	meta[key] = value
	msg.Meta = meta
	return msg
}

// stampRuntimeRun marks msg with the run that wrote it, so recovery can
// ignore history from an earlier run of the same session.
func stampRuntimeRun(ctx context.Context, msg types.Message) types.Message {
	runID := runIDFrom(ctx)
	if runID == "" {
		return msg
	}
	return stampMeta(msg, metaRuntimeRun, runID)
}

// stampResumeSettlement marks msg with the checkpoint settlement scope
// carried by ctx. Without a scope the message is returned unchanged.
func stampResumeSettlement(ctx context.Context, msg types.Message) types.Message {
	scope, ok := resumeSettlementFrom(ctx)
	if !ok {
		return msg
	}
	return stampMeta(msg, metaResumeSettlement, scope)
}

func runtimeRunFromMessage(msg types.Message) (string, bool) {
	raw, ok := msg.Meta[metaRuntimeRun]
	if !ok {
		return "", false
	}
	runID, ok := raw.(string)
	if !ok || runID == "" {
		return "", false
	}
	return runID, true
}

func decodeResumeSettlement(value any) (resumeSettlement, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return resumeSettlement{}, fmt.Errorf("%w: unreadable resume settlement metadata", types.ErrCheckpointIncompatible)
	}
	var scope resumeSettlement
	if err := jsonv2.Unmarshal(raw, &scope); err != nil {
		return resumeSettlement{}, fmt.Errorf("%w: malformed resume settlement metadata: %s", types.ErrCheckpointIncompatible, err)
	}
	if !scope.valid() {
		return resumeSettlement{}, fmt.Errorf("%w: incomplete resume settlement metadata", types.ErrCheckpointIncompatible)
	}
	return scope, nil
}

func resumeSettlementFromMessage(msg types.Message) (resumeSettlement, bool) {
	raw, ok := msg.Meta[metaResumeSettlement]
	if !ok {
		return resumeSettlement{}, false
	}
	scope, err := decodeResumeSettlement(raw)
	if err != nil {
		return resumeSettlement{}, false
	}
	return scope, true
}

// scopedResumeResults returns the durable results already settled for
// pending under cp's settlement scope. Results without the matching scope
// never authorize a settlement, and only pending call ids count.
func scopedResumeResults(h stores.History, cp stores.Checkpoint, pending []types.ToolUse) map[string]types.ToolResult {
	if len(pending) == 0 {
		return nil
	}
	want, ok := resumeSettlementFor(cp)
	if !ok {
		return nil
	}
	pendingIDs := make(map[string]bool, len(pending))
	for _, call := range pending {
		if call.ID != "" {
			pendingIDs[call.ID] = true
		}
	}
	if len(pendingIDs) == 0 {
		return nil
	}
	var settled map[string]types.ToolResult
	for _, msg := range h.Messages {
		scope, ok := resumeSettlementFromMessage(msg)
		if !ok || scope != want {
			continue
		}
		for _, block := range msg.Blocks {
			tr, ok := block.(types.ToolResult)
			if !ok || !pendingIDs[tr.ID] {
				continue
			}
			if settled == nil {
				settled = make(map[string]types.ToolResult)
			}
			if _, dup := settled[tr.ID]; !dup {
				settled[tr.ID] = tr
			}
		}
	}
	return settled
}
