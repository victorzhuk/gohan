package gohan

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/internal/tooldefaults"
)

type egressClientContextKey struct{}

// EgressClient returns the HTTP client supplied for the current tool call.
func EgressClient(ctx context.Context) *http.Client {
	client, _ := ctx.Value(egressClientContextKey{}).(*http.Client)
	return client
}

func withEgressClient(ctx context.Context, c *http.Client) context.Context {
	return context.WithValue(ctx, egressClientContextKey{}, c)
}

// toolConfig collects everything the NewTool options touch: the spec the
// tool value carries and the schema derivation knobs the driver maps onto
// the types.SchemaBuilder.
type toolConfig struct {
	spec      types.ToolSpec
	schema    []types.SchemaOption
	hasEffect bool
	hasRisk   bool
}

// ToolOption adjusts a tool at construction. NewTool maps each option onto
// the spec and the schema builder.
type ToolOption func(*toolConfig)

// WithEffect sets the declared effect and defaults the risk from it:
// ReadOnly→Low, Idempotent→Medium, SideEffect→High. The declaration is
// required: NewTool refuses a tool built without one, even though
// ReadOnly is the zero value. An explicit WithRisk keeps the risk in
// either option order.
func WithEffect(e types.Effect) ToolOption {
	return func(c *toolConfig) {
		c.spec.Effect = e
		c.hasEffect = true
		if !c.hasRisk {
			c.spec.Risk = defaultRisk(e)
		}
	}
}

// WithScopes lists the scopes a principal needs to call the tool.
func WithScopes(scopes ...string) ToolOption {
	return func(c *toolConfig) { c.spec.RequiredScopes = scopes }
}

// WithTimeout overrides the effect-derived default timeout.
func WithTimeout(d time.Duration) ToolOption {
	return func(c *toolConfig) { c.spec.Timeout = d }
}

// WithRisk overrides the effect-derived risk classification, in either
// order relative to WithEffect.
func WithRisk(r types.RiskTier) ToolOption {
	return func(c *toolConfig) {
		c.spec.Risk = r
		c.hasRisk = true
	}
}

// Deferred registers the tool as governed but not prompt-loaded until
// discovered.
func Deferred() ToolOption {
	return func(c *toolConfig) { c.spec.Deferred = true }
}

// WithEgress declares the connection policy for a tool.
func WithEgress(p types.EgressPolicy) ToolOption {
	return func(c *toolConfig) {
		policy := p
		policy.Allow = append([]string(nil), p.Allow...)
		policy.Schemes = append([]string(nil), p.Schemes...)
		c.spec.Egress = &policy
	}
}

// WithHTTP declares that a tool reaches the network.
func WithHTTP() ToolOption {
	return func(c *toolConfig) { c.spec.Network = true }
}

// WithExfil declares that a tool can send data outside the run.
func WithExfil() ToolOption {
	return func(c *toolConfig) {
		c.spec.Capabilities.Exfil = true
		c.spec.Network = true
	}
}

// WithPrivateRead declares that a tool can read private run data.
func WithPrivateRead() ToolOption {
	return func(c *toolConfig) { c.spec.Capabilities.PrivateRead = true }
}

// WithRawArgs allows untyped argument fields in the schema.
func WithRawArgs() ToolOption {
	return func(c *toolConfig) { c.schema = append(c.schema, types.WithRawArgs()) }
}

// ExcludeFields removes the named fields from the derived schema:
// identity is injected by the runtime, never set by the model.
func ExcludeFields(names ...string) ToolOption {
	return func(c *toolConfig) {
		c.schema = append(c.schema, types.WithIdentityFields(NewIdentityFieldMatcher(names...)))
	}
}

func defaultRisk(e types.Effect) types.RiskTier {
	switch e {
	case types.SideEffect:
		return types.RiskHigh
	case types.Idempotent:
		return types.RiskMedium
	default:
		return types.RiskLow
	}
}

// tool is the concrete value NewTool returns: built once, shared by every
// run, with all per-request state taken from ctx and args.
type tool[In, Out any] struct {
	spec    types.ToolSpec
	fn      func(context.Context, In) (Out, error)
	builder *types.SchemaBuilder
}

// Spec returns the tool's declaration.
func (t *tool[In, Out]) Spec() types.ToolSpec { return t.spec }

// Call runs the tool function under the spec's timeout and maps the
// result onto model-visible blocks. The returned error is the tool
// function's own; classification into an Outcome happens on the tool step.
func (t *tool[In, Out]) Call(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, t.spec.Timeout)
	defer cancel()
	return t.callUnbounded(ctx, args)
}

// callUnbounded runs the tool function on ctx as given: the sub-flow
// call boundary is bounded by the child's derived wall clock and the
// parent context, not by the tool default timeout.
func (t *tool[In, Out]) callUnbounded(ctx context.Context, args json.RawMessage) (types.ToolResult, error) {
	var in In
	if len(args) > 0 {
		if err := t.builder.Decode(args, &in); err != nil {
			return types.ToolResult{}, fmt.Errorf("gohan: tool arguments: %w", err)
		}
	}
	out, err := t.fn(ctx, in)
	if err != nil {
		return types.ToolResult{}, err
	}
	return outBlocks(out)
}

// NewTool builds a tool value from an input struct type and a function.
// The schema is derived from In once, here, in strict-compatible shape.
// The name grammar is enforced at construction: an invalid name returns
// types.ErrToolName and the tool never reaches Build. An omitted effect
// refuses construction: every tool declares its effect with WithEffect.
//
// Build owns the cross-tool checks: CheckToolCollisions for name and
// reserved-name collisions, CheckToolSet for manifest renames.
func NewTool[In, Out any](name, desc string, fn func(context.Context, In) (Out, error), opts ...ToolOption) (*tool[In, Out], error) {
	if err := CheckToolName(name); err != nil {
		return nil, err
	}
	cfg := toolConfig{spec: types.ToolSpec{
		Name:        name,
		Description: desc,
		MaxOutput:   tooldefaults.MaxOutput,
	}}
	for _, opt := range opts {
		opt(&cfg)
	}
	if !cfg.hasEffect {
		return nil, fmt.Errorf("gohan: tool %q declares no effect; pass WithEffect", name)
	}
	if cfg.spec.Timeout == 0 {
		cfg.spec.Timeout = tooldefaults.Timeout(cfg.spec.Effect)
	}
	builder := types.NewSchemaBuilder(cfg.schema...)
	schema, err := builder.Schema(reflect.TypeFor[In]())
	if err != nil {
		return nil, fmt.Errorf("gohan: tool %s schema: %w", name, err)
	}
	cfg.spec.Schema = schema
	return &tool[In, Out]{spec: cfg.spec, fn: fn, builder: builder}, nil
}
