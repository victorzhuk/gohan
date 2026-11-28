package gohan

import (
	"context"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/compat/requesthuman"
)

// RequestHumanName is the harness-reserved name of the handoff tool.
const RequestHumanName = "request_human"

// NewRequestHumanTool builds the governed request_human tool. Its call
// never renders as a ToolResult: it returns the terminal HandoffError the
// lifecycle closes the run with.
//
// Deprecated: std/flow.NewRequestHumanTool is the canonical constructor.
// This legacy copy is frozen and will be removed before v1.
func NewRequestHumanTool() (types.Tool, error) {
	return NewTool(RequestHumanName, requesthuman.Description,
		func(ctx context.Context, args requesthuman.Args) (struct{}, error) {
			return struct{}{}, &types.HandoffError{Context: requesthuman.Context(args)}
		},
		WithEffect(types.ReadOnly))
}
