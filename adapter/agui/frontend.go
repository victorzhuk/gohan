package agui

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

var frontendToolNameRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

const defaultFrontendSchema = `{"type":"object","additionalProperties":false}`

// FrontendTool is one client-declared tool registered for a run.
type FrontendTool struct {
	spec types.ToolSpec
}

type FrontendToolOption func(*FrontendTool)

// WithFrontendEffect raises the declared effect for one tool. The default is
// types.ReadOnly; the server must pass this explicitly per tool name.
func WithFrontendEffect(e types.Effect) FrontendToolOption {
	return func(t *FrontendTool) {
		t.spec.Effect = e
	}
}

// WithFrontendExfil opts a trusted UI out of the default exfiltration
// capability. The default is true.
func WithFrontendExfil(allow bool) FrontendToolOption {
	return func(t *FrontendTool) {
		t.spec.Capabilities.Exfil = allow
	}
}

// NewFrontendTool converts one RunAgentInput tools[] entry into a frontend
// tool. An empty Parameters becomes an object schema with additionalProperties
// false.
func NewFrontendTool(t Tool, opts ...FrontendToolOption) (*FrontendTool, error) {
	if !frontendToolNameRe.MatchString(t.Name) {
		return nil, fmt.Errorf("agui: tool %q: %w", t.Name, types.ErrToolName)
	}
	schema := json.RawMessage(defaultFrontendSchema)
	if len(t.Parameters) > 0 {
		var probe json.RawMessage
		if err := json.Unmarshal(t.Parameters, &probe); err != nil {
			return nil, fmt.Errorf("agui: tool %q parameters: %w", t.Name, err)
		}
		schema = t.Parameters
	}
	ft := &FrontendTool{
		spec: types.ToolSpec{
			Name:        t.Name,
			Description: t.Description,
			Schema:      schema,
			Effect:      types.ReadOnly,
			Trust:       types.Untrusted,
			Capabilities: types.Capabilities{
				Exfil: true,
			},
		},
	}
	for _, opt := range opts {
		opt(ft)
	}
	return ft, nil
}

// Spec returns the declaration registered for the run.
func (t *FrontendTool) Spec() types.ToolSpec {
	return t.spec
}

// Call suspends the run until the client answers the tool call. It never
// executes anything; the client's TOOL_CALL_RESULT event resumes the run with
// the content as the result. The payload is the backend tool call id stamped
// in ctx, or the raw args outside a carried call.
func (t *FrontendTool) Call(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	var payload any = json.RawMessage(args)
	if call, ok := types.ToolUseFrom(ctx); ok && call.ID != "" {
		payload = call.ID
	}
	return types.ToolResult{}, gohan.SuspendTool(types.AwaitingTool, payload)
}
