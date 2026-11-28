package flow

import (
	"context"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

// Exported default descriptions of the request_human tool. A stack
// composes a customized handoff tool from them instead of forking the
// constructor; the argument struct tags below carry the same strings.
const (
	// RequestHumanDescription is the default model-facing description of
	// the request_human tool.
	RequestHumanDescription = "Hand the conversation to a human operator. The run ends; no further model turns happen."

	// RequestHumanReasonDescription describes the reason argument.
	RequestHumanReasonDescription = "why the model is handing the conversation to a human"
	// RequestHumanSkillDescription describes the skill argument.
	RequestHumanSkillDescription = "optional skill the operator needs"
	// RequestHumanFieldsDescription describes the fields argument.
	RequestHumanFieldsDescription = "optional free-form detail for the operator"
)

type requestHumanArgs struct {
	Reason string            `json:"reason" desc:"why the model is handing the conversation to a human"`
	Skill  string            `json:"skill" desc:"optional skill the operator needs"`
	Fields map[string]string `json:"fields" desc:"optional free-form detail for the operator"`
}

type requestHumanResult struct{}

// NewRequestHumanTool builds the governed request_human tool under the
// reserved name: ReadOnly effect, Trusted trust, a call that never renders
// as a ToolResult but returns the terminal HandoffError the lifecycle
// closes the run with. The lifecycle owns the single terminal close; the
// tool is not auto-registered.
func NewRequestHumanTool() (types.Tool, error) {
	return gohan.NewTool(gohan.RequestHumanName, RequestHumanDescription,
		func(ctx context.Context, args requestHumanArgs) (requestHumanResult, error) {
			return requestHumanResult{}, &types.HandoffError{Context: types.HandoffContext{
				Reason: args.Reason,
				Skill:  args.Skill,
				Fields: args.Fields,
			}}
		},
		gohan.WithEffect(types.ReadOnly))
}
