// Package flow ships the governed single-call recipes Extract and Classify
// (flow.extract-recipe, flow.classify-recipe). Dependency direction: this
// leaf imports the floor core/types and the driver package gohan for the
// Flow contract; it imports no other core package.
package flow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/structured"
)

// metricRefusalAsJSON counts refusals the recipes classified from a
// schema-valid payload.
const metricRefusalAsJSON = "gohan.model.refusal_as_json"

// gohanRespondDescription is the short description the single fallback tool
// carries: its arguments are the structured answer.
const gohanRespondDescription = "Return the structured answer as this tool's JSON arguments."

// Option configures a recipe's bounded repair behavior.
type Option func(*config)

type config struct {
	repairs  int
	schema   json.RawMessage
	flow     string
	governed bool
}

func (c config) attempts() int { return 1 + c.repairs }

// WithSchema pins the request's response schema instead of the one
// derived for Out, for a caller whose schema is runtime data.
func WithSchema(schema json.RawMessage) Option {
	return func(c *config) { c.schema = schema }
}

// WithRepairs bounds the repair turns a recipe spends before it refuses
// (structured-output.validate-and-repair). The default is one.
func WithRepairs(n int) Option {
	return func(c *config) {
		if n >= 0 {
			c.repairs = n
		}
	}
}

// WithFlow names the flow whose policy governs the recipe: its model
// chain, system instruction, output ceiling and limits apply to every
// call, repair and redirect. An unknown flow, or a flow bound to another
// profile, fails at construction. Judge, Title and declarative callers
// keep profile-only construction.
func WithFlow(flow string) Option {
	return func(c *config) { c.flow, c.governed = flow, true }
}

// Extract returns a Flow over document blocks that makes one model call
// with the strict schema derived for Out, rejects the original JSON
// against the effective schema before any typed decode, validates the
// decoded value through the structured-output validator, and returns the
// typed value only after validation passes. The governed model call and
// the repair instruction come from the Stack and the named profile;
// construction problems surface at Invoke, before any provider call. No
// tool is ever offered.
func Extract[Out any](s *gohan.Stack, profile string, opts ...Option) gohan.Flow[[]types.Block, Out] {
	c := newConfig(opts)
	schema, schemaErr := schemaFor[Out]()
	if c.schema != nil {
		schema, schemaErr = c.schema, nil
	}
	rc, repair, buildErr := bind(s, profile, "flow.extract", c)
	var check func([]byte) error
	if buildErr == nil {
		buildErr = schemaErr
	}
	if buildErr == nil {
		check, buildErr = schemaCheck(schema, rc.Provider)
	}
	return gohan.FlowFunc[[]types.Block, Out]("flow.extract", func(ctx context.Context, in []types.Block) (Out, error) {
		if buildErr != nil {
			var zero Out
			return zero, buildErr
		}
		return call(ctx, rc, repair, schema, in, c, rc.Constrained, func(text string) (Out, error) {
			return decodeValidated[Out](text, check)
		})
	})
}

// Classify returns a Flow that makes one model call constrained to a
// single label from labels. A value outside the label set takes one
// ValidateRepair turn, then fails as a Permanent model error
// (flow.classify-recipe). The governed model call and the repair
// instruction come from the Stack and the named profile; construction
// problems surface at Invoke, before any provider call. No tool is ever
// offered.
func Classify[L ~string](s *gohan.Stack, profile string, labels []L, opts ...Option) gohan.Flow[[]types.Block, L] {
	c := newConfig(opts)
	rc, repair, bindErr := bind(s, profile, "flow.classify", c)
	buildErr := bindErr
	if len(labels) == 0 {
		buildErr = errors.New("flow.classify: labels must not be empty")
	}
	var schema json.RawMessage
	var check func([]byte) error
	if buildErr == nil {
		schema, buildErr = labelSchema(labels)
	}
	if buildErr == nil {
		check, buildErr = schemaCheck(schema, rc.Provider)
	}
	return gohan.FlowFunc[[]types.Block, L]("flow.classify", func(ctx context.Context, in []types.Block) (L, error) {
		if buildErr != nil {
			var zero L
			return zero, buildErr
		}
		out, err := call(ctx, rc, repair, schema, in, c, rc.Constrained, func(text string) (L, error) {
			checkErr := check([]byte(text))
			var choice struct {
				Label L `json:"label"`
			}
			decodeErr := json.Unmarshal([]byte(text), &choice)
			for _, l := range labels {
				if decodeErr == nil && choice.Label == l {
					if checkErr != nil {
						var zero L
						return zero, checkErr
					}
					return choice.Label, nil
				}
			}
			if decodeErr != nil {
				if checkErr != nil {
					var zero L
					return zero, checkErr
				}
				var zero L
				return zero, decodeErr
			}
			var zero L
			return zero, outOfSetError{fmt.Errorf("label %q outside the label set", choice.Label)}
		})
		return out, err
	})
}

// bind resolves the recipe's governed model call, the caller's repair
// instruction, and the flow policy the caller selected from the Stack. A
// nil stack or an unknown profile becomes the constructor error the flow
// returns before its first provider call.
func bind(s *gohan.Stack, profile, consumer string, c config) (gohan.RecipeCall, string, error) {
	if s == nil {
		return gohan.RecipeCall{}, "", fmt.Errorf("%s: nil stack", consumer)
	}
	rc, err := s.RecipeModel(profile)
	if c.governed {
		rc, err = s.RecipeModelFor(profile, c.flow)
	}
	if err != nil {
		return gohan.RecipeCall{}, "", fmt.Errorf("%s: %w", consumer, err)
	}
	return rc, s.Prompts().RepairInstruction, nil
}

func newConfig(opts []Option) config {
	c := config{repairs: 1}
	for _, o := range opts {
		o(&c)
	}
	return c
}

// outOfSetError marks a decode that produced a well-formed value outside
// the recipe's accepted set: after the repair turns are spent, it is a
// Permanent model error, not a schema failure.
type outOfSetError struct{ err error }

func (e outOfSetError) Error() string { return e.err.Error() }

// refusedAsJSON records the refusal metric once for a payload that decoded
// and validated but carries a refusal phrase, then refuses the attempt
// with a ContentPolicy model error and no repair turn.
func refusedAsJSON(ctx context.Context, rc gohan.RecipeCall) *types.ModelError {
	if tel := types.TelemetryFrom(ctx); tel != nil {
		tel.Count(ctx, metricRefusalAsJSON, 1, types.String(types.KeyModelProfile, rc.Provider))
	}
	return &types.ModelError{Class: types.ClassContentPolicy, Provider: rc.Provider}
}

// refusalFinish refuses an attempt the provider ended with FinishRefusal:
// the payload is discarded undecoded and no repair turn runs.
func refusalFinish(rc gohan.RecipeCall) *types.ModelError {
	return &types.ModelError{Class: types.ClassContentPolicy, Provider: rc.Provider}
}

// call drains one governed model call per attempt and classifies the
// result: a decode or validation failure spends a repair turn, a refusal
// phrased as schema-valid JSON or a refusal finish is returned as a
// ContentPolicy model error with no decode and no repair turn, and a
// passing attempt returns its decoded value. The repair turn speaks only
// the caller's RepairInstruction; a set without one adds no prompt text.
func call[Out any](ctx context.Context, rc gohan.RecipeCall, repair string, schema json.RawMessage, in []types.Block, c config, constrained bool, decode func(string) (Out, error)) (Out, error) {
	ctx = rc.Invocation(ctx)
	opts := types.ModelOptions{}
	var tools []types.ToolSpec
	if constrained {
		opts.ResponseSchema = schema
	} else {
		tools = []types.ToolSpec{{
			Name:        "gohan_respond",
			Description: gohanRespondDescription,
			Schema:      schema,
		}}
		opts.ToolChoice = types.ToolChoiceAny
	}
	req := types.ModelRequest{
		Messages: []types.Message{{Role: types.RoleUser, Blocks: in}},
		Tools:    tools,
		Options:  opts,
	}
	var zero Out
	var lastErr error
	for range c.attempts() {
		text, callID, finish, err := drain(ctx, rc.Call, req, constrained)
		if err != nil {
			return zero, err
		}
		if finish == types.FinishRefusal {
			return zero, refusalFinish(rc)
		}
		value, err := decode(text)
		switch {
		case err == nil:
			if _, refused := structured.Classify(value); refused {
				return zero, refusedAsJSON(ctx, rc)
			}
			return value, nil
		case errors.As(err, new(outOfSetError)):
			lastErr = &types.ModelError{Class: types.ClassPermanent, Provider: rc.Provider}
		default:
			lastErr = fmt.Errorf("structured output: %w: %s", types.ErrStructuredOutput, err)
		}
		if constrained {
			blocks := []types.Block{types.Text{Text: lastErr.Error()}}
			if repair != "" {
				blocks = append(blocks, types.Text{Text: repair})
			}
			req.Messages = append(req.Messages,
				types.Message{Role: types.RoleAssistant, Blocks: []types.Block{types.Text{Text: text}}},
				types.Message{Role: types.RoleUser, Blocks: blocks},
			)
			continue
		}
		id := callID
		if id == "" {
			id = "call_gohan_respond"
		}
		args := json.RawMessage(text)
		if !json.Valid(args) {
			args = json.RawMessage("null")
		}
		blocks := []types.Block{types.ToolResult{
			ID:      id,
			Content: []types.Block{types.Text{Text: lastErr.Error()}},
			Error:   &types.ToolError{Kind: types.Retryable, Message: lastErr.Error()},
		}}
		if repair != "" {
			blocks = append(blocks, types.Text{Text: repair})
		}
		req.Messages = append(req.Messages,
			types.Message{Role: types.RoleAssistant, Blocks: []types.Block{types.ToolUse{
				ID:   id,
				Name: "gohan_respond",
				Args: args,
			}}},
			types.Message{Role: types.RoleUser, Blocks: blocks},
		)
	}
	return zero, lastErr
}

// drain collects the payload of one governed model call and reports the
// last finish reason the stream carried. Constrained mode returns the text
// deltas. Fallback mode prefers a complete ToolUse.Args chunk, then the
// accumulated tool-argument deltas, then the text, and captures the
// tool-call ID for the repair turn.
func drain(ctx context.Context, next types.ModelFunc, req types.ModelRequest, constrained bool) (string, string, types.FinishReason, error) {
	var text, args, complete []byte
	callID := ""
	var finish types.FinishReason
	for chunk, err := range next(ctx, req) {
		if err != nil {
			return "", "", "", err
		}
		switch chunk.Kind {
		case types.DeltaText:
			text = append(text, chunk.Delta...)
		case types.DeltaToolArgs:
			args = append(args, chunk.Delta...)
		}
		if chunk.Finish != "" {
			finish = chunk.Finish
		}
		if chunk.ToolUse != nil {
			if chunk.ToolUse.ID != "" {
				callID = chunk.ToolUse.ID
			}
			if len(chunk.ToolUse.Args) > 0 {
				complete = append(complete[:0], chunk.ToolUse.Args...)
			}
		}
	}
	if !constrained {
		switch {
		case len(complete) > 0:
			return string(complete), callID, finish, nil
		case len(args) > 0:
			return string(args), callID, finish, nil
		}
	}
	return string(text), callID, finish, nil
}

// schemaFor derives the strict schema through the floor's SchemaBuilder,
// never a second derivation.
func schemaFor[Out any]() (json.RawMessage, error) {
	return structured.ToolSchema{Strict: true}.Schema(reflect.TypeFor[Out]())
}

// labelSchema derives the strict schema for the single-label choice and
// pins the caller's label set onto it as the enum; the enum values are
// runtime data, so the tag walker cannot carry them.
func labelSchema[L ~string](labels []L) (json.RawMessage, error) {
	raw, err := structured.ToolSchema{Strict: true}.Schema(reflect.TypeFor[struct {
		Label L `json:"label" desc:"one label from the configured set"`
	}]())
	if err != nil {
		return nil, err
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fmt.Errorf("structured output: %w: %s", types.ErrStructuredOutput, err)
	}
	props, _ := schema["properties"].(map[string]any)
	label, _ := props["label"].(map[string]any)
	if label == nil {
		return nil, fmt.Errorf("structured output: %w: schema has no label property", types.ErrStructuredOutput)
	}
	enum := make([]any, len(labels))
	for i, l := range labels {
		enum[i] = string(l)
	}
	label["enum"] = enum
	out, err := json.Marshal(schema)
	if err != nil {
		return nil, fmt.Errorf("structured output: %w: %s", types.ErrStructuredOutput, err)
	}
	return json.RawMessage(out), nil
}
