// Package requesthuman holds the frozen legacy request_human descriptor the
// deprecated core.NewRequestHumanTool serves. core cannot import std, so the
// legacy literals freeze here instead of staying editable in core:
// std/flow.NewRequestHumanTool is the canonical constructor and owns its own
// descriptor, and std/flow's parity test asserts this copy stays identical.
// This leaf is not a second editable source: no new behaviour.
package requesthuman

import "github.com/victorzhuk/gohan/core/types"

// Description is the frozen legacy model-facing tool description.
const Description = "Hand the conversation to a human operator. The run ends; no further model turns happen."

// Args is the frozen legacy argument shape: JSON keys, requiredness and
// field schema must not change.
type Args struct {
	Reason string            `json:"reason" desc:"why the model is handing the conversation to a human"`
	Skill  string            `json:"skill" desc:"optional skill the operator needs"`
	Fields map[string]string `json:"fields" desc:"optional free-form detail for the operator"`
}

// Context transfers parsed legacy arguments onto the handoff context the
// lifecycle persists.
func Context(a Args) types.HandoffContext {
	return types.HandoffContext{Reason: a.Reason, Skill: a.Skill, Fields: a.Fields}
}
