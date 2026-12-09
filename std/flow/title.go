// Package flow ships the governed single-call recipes Extract and Classify
// (flow.extract-recipe, flow.classify-recipe). Dependency direction: this
// leaf imports the floor core/types and the driver package gohan for the
// Flow contract; it imports no other core package.
package flow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/structured"
)

// DefaultTitleInstruction is the one model-facing sentence the title recipe
// adds ahead of the conversation blocks when the stack's PromptSet carries
// no TitleInstruction. The automatic child-run title reads only the
// PromptSet, so the manifest hashes exactly what the model receives.
const DefaultTitleInstruction = "Write a title for this conversation in at most six words. Answer with a JSON string."

// titleSchema is the response schema Title pins on a constrained model:
// Extract derives its schema from Out, and a string Out has no struct
// schema to derive.
var titleSchema = json.RawMessage(`{"type":"string"}`)

// titleCostFeature is the cost tag the harness's automatic title child run
// carries on its requests; core stamps the same feature on the run row.
const titleCostFeature = "title"

// titleMode selects the request shape of the one internal title
// implementation: modeSchema pins the string response schema for a
// constrained model, modeText sends one plain request with no tool and no
// schema and accepts the JSON-string answer.
type titleMode int

const (
	modeText titleMode = iota
	modeSchema
)

// Title returns a Flow that names a conversation: one governed model call
// over the session's first exchange, constrained to at most six words. A
// constrained model gets the pinned string response schema; an unconstrained
// model gets the plain text request and is never offered a tool. The
// instruction rides as a system block ahead of the input, so the recipe's
// validation stays the recipe's own.
func Title(s *gohan.Stack, profile string, opts ...Option) gohan.Flow[[]types.Block, string] {
	c := newConfig(opts)
	rc, repair, buildErr := bind(s, profile, "flow.title", config{})
	mode := modeText
	instruction := DefaultTitleInstruction
	if buildErr == nil {
		if from := s.Prompts().TitleInstruction; from != "" {
			instruction = from
		}
		if rc.Constrained {
			mode = modeSchema
			if err := types.ValidateStrictSchema(titleSchema); err != nil {
				buildErr = &types.ModelError{Class: types.ClassPermanent, Provider: rc.Provider, Err: err}
			}
		}
	}
	return gohan.FlowFunc[[]types.Block, string]("flow.title", func(ctx context.Context, in []types.Block) (string, error) {
		if buildErr != nil {
			return "", buildErr
		}
		title, err := runTitle(ctx, rc, instruction, in, mode, c.attempts(), repair, "")
		if err != nil {
			return "", err
		}
		return ClipTitle(title), nil
	})
}

// TitleHook is the std implementation of gohan.TitleHook: it resolves the
// profile with TitleProfile and binds the automatic title call — one plain
// text request with no tool and no response schema, the title cost tag, the
// JSON-string answer decoded exactly once with no repair — over the stack's
// governed recipe model. The instruction is read from the stack's PromptSet
// verbatim: an empty TitleInstruction sends no instruction block, so the
// manifest never diverges from what the model received.
func TitleHook(s *gohan.Stack, requested string, profiles map[string]types.ModelProfile) (string, gohan.TitleFunc) {
	profile := TitleProfile(profiles, requested)
	if profile == "" || s == nil {
		return "", nil
	}
	return profile, func(ctx context.Context, blocks []types.Block) (string, error) {
		rc, err := s.RecipeModel(profile)
		if err != nil {
			return "", err
		}
		title, err := runTitle(ctx, rc, s.Prompts().TitleInstruction, blocks, modeText, 1, "", titleCostFeature)
		if err != nil {
			return "", err
		}
		return ClipTitle(title), nil
	}
}

// TitleProfile resolves the profile the title recipe runs on: an explicit
// non-empty requested name wins, even one the profile set does not know, so
// an unknown choice never fails Build. The fallback is the profile with the
// lowest uncached input and output price, ties going to the
// lexicographically smaller name. No candidates and no explicit name
// resolve to "".
func TitleProfile(profiles map[string]types.ModelProfile, requested string) string {
	if requested != "" {
		return requested
	}
	best := ""
	var bestCost float64
	for name, p := range profiles {
		cost := p.Pricing.Input + p.Pricing.Output
		if best == "" || cost < bestCost || (cost == bestCost && name < best) {
			best, bestCost = name, cost
		}
	}
	return best
}

// runTitle is the one internal title implementation: it sends the
// instruction ahead of the input blocks and drains one governed model call
// per attempt, accepting the JSON-string answer and classifying a refusal
// phrased as one. attempts bounds the calls and repair rides the caller's
// repair instruction; the automatic child run passes one attempt, no repair
// and the title cost tag.
func runTitle(ctx context.Context, rc gohan.RecipeCall, instruction string, in []types.Block, mode titleMode, attempts int, repair, costFeature string) (string, error) {
	req := types.ModelRequest{
		Messages: []types.Message{{Role: types.RoleUser, Blocks: titleBlocks(instruction, in)}},
		Metadata: types.RequestMetadata{CostTags: types.CostTags{Feature: costFeature}},
	}
	if mode == modeSchema {
		req.Options.ResponseSchema = titleSchema
	}
	var lastErr error
	for range attempts {
		text, _, finish, err := drain(ctx, rc.Call, req, true)
		if err != nil {
			return "", err
		}
		if finish == types.FinishRefusal {
			return "", refusalFinish(rc)
		}
		title, err := decodeTitle(text)
		if err == nil {
			if _, refused := structured.Classify(title); refused {
				return "", refusedAsJSON(ctx, rc)
			}
			return title, nil
		}
		lastErr = fmt.Errorf("structured output: %w: %s", types.ErrStructuredOutput, err)
		if repair == "" {
			break
		}
		req.Messages = append(req.Messages,
			types.Message{Role: types.RoleAssistant, Blocks: []types.Block{types.Text{Text: text}}},
			types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: repair}}},
		)
	}
	return "", lastErr
}

// decodeTitle accepts the JSON-string answer the recipe asks for. One
// decode: the caller decides the failure.
func decodeTitle(text string) (string, error) {
	var title string
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &title); err != nil {
		return "", err
	}
	return title, nil
}

func titleBlocks(instruction string, in []types.Block) []types.Block {
	if instruction == "" {
		return in
	}
	return append([]types.Block{titleBlock(instruction)}, in...)
}

func titleBlock(instruction string) types.Text {
	return types.Text{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginSystem}},
		Text:      instruction,
	}
}

// ClipTitle enforces the six-word ceiling the recipe promises even when a
// model ignores the instruction.
func ClipTitle(s string) string {
	words := strings.Fields(s)
	if len(words) <= 6 {
		return strings.TrimSpace(s)
	}
	return strings.Join(words[:6], " ")
}
