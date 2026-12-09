package flow

import (
	"context"
	"encoding/json"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/structured"
)

type judgeScore struct {
	Score float64 `json:"score" min:"0" max:"1"`
}

type judgeDecider[In any] struct {
	rc       gohan.RecipeCall
	repair   string
	rubric   string
	schema   json.RawMessage
	buildErr error
}

// Decide runs one governed model call scoring the input against the rubric
// on a [0, 1] scale. Construction problems surface before any provider
// call; the score itself is the decision value, so confidence is 1.
func (d judgeDecider[In]) Decide(ctx context.Context, in In) (types.Decision[float64], error) {
	var zero types.Decision[float64]
	if d.buildErr != nil {
		return zero, d.buildErr
	}
	rendered, err := inputBlocks(in)
	if err != nil {
		return zero, err
	}
	blocks := rendered
	if d.rubric != "" {
		blocks = append([]types.Block{types.Text{Text: d.rubric}}, rendered...)
	}
	out, err := call(ctx, d.rc, d.repair, d.schema, blocks, newConfig(nil), d.rc.Constrained,
		func(s string) (judgeScore, error) {
			var v judgeScore
			if err := json.Unmarshal([]byte(s), &v); err != nil {
				return judgeScore{}, err
			}
			if err := structured.Validate(v); err != nil {
				return judgeScore{}, err
			}
			return v, nil
		})
	if err != nil {
		return zero, err
	}
	return types.Decision[float64]{Value: out.Score, Confidence: 1}, nil
}

// Judge returns a Decider that scores its state in [0, 1] through one
// Extract-style governed model call. An empty rubric sends only the
// rendered input; the rubric otherwise travels as a leading text block.
func Judge[In any](s *gohan.Stack, profile string, rubric string) types.Decider[In, float64] {
	var d judgeDecider[In]
	d.rubric = rubric
	rc, repair, err := bind(s, profile, "flow.judge", config{})
	if err != nil {
		d.buildErr = err
		return d
	}
	d.rc = rc
	d.repair = repair
	schema, err := schemaFor[judgeScore]()
	if err != nil {
		d.buildErr = err
		return d
	}
	d.schema = schema
	return d
}
