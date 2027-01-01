package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/victorzhuk/gohan/core/types"
)

const maxUnaryResponseBytes = 8 << 20

type unaryCompletion struct {
	Model   string `json:"model"`
	Choices []struct {
		Index   int `json:"index"`
		Message struct {
			Content   string            `json:"content"`
			Refusal   string            `json:"refusal"`
			ToolCalls []json.RawMessage `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *wireUsage       `json:"usage"`
	Error *wireErrorDetail `json:"error"`
}

func usesTools(req types.ModelRequest) bool {
	if len(req.Tools) > 0 {
		return true
	}
	for _, msg := range req.Messages {
		for _, block := range msg.Blocks {
			switch block.(type) {
			case types.ToolUse, types.ToolResult:
				return true
			}
		}
	}
	return false
}

func (p *Provider) unary(ctx context.Context, body io.Reader, req types.ModelRequest, keyID, token string, yield func(types.ModelChunk, error) bool) {
	raw, err := io.ReadAll(io.LimitReader(body, maxUnaryResponseBytes+1))
	if ctx.Err() != nil {
		yield(types.ModelChunk{}, context.Cause(ctx))
		return
	}
	fail := func(class types.ErrorClass, err error) {
		yield(types.ModelChunk{}, &types.ModelError{
			Class:    class,
			Provider: p.profile.Name,
			Err:      errors.New(redactToken(token, err.Error())),
		})
	}
	if err != nil {
		fail(types.ClassTransient, fmt.Errorf("read completion: %w", err))
		return
	}
	if len(raw) > maxUnaryResponseBytes {
		fail(types.ClassPermanent, errors.New("completion exceeds response limit"))
		return
	}
	var result unaryCompletion
	if err := json.Unmarshal(raw, &result); err != nil {
		fail(types.ClassTransient, errors.New("decode completion"))
		return
	}
	if result.Error != nil {
		fail(frameErrorClass(*result.Error), fmt.Errorf("provider error: %s", result.Error.Message))
		return
	}
	if len(result.Choices) == 0 {
		fail(types.ClassTransient, errors.New("completion has no choice"))
		return
	}
	if len(result.Choices) > 1 {
		fail(types.ClassPermanent, fmt.Errorf("completion carries %d choices; multi-choice responses are unsupported", len(result.Choices)))
		return
	}
	choice := result.Choices[0]
	if choice.Index != 0 {
		fail(types.ClassPermanent, fmt.Errorf("completion carries choice index %d; only index 0 is supported", choice.Index))
		return
	}
	if len(choice.Message.ToolCalls) != 0 {
		fail(types.ClassPermanent, errors.New("unary completion returned tool calls"))
		return
	}
	var finish types.FinishReason
	text := choice.Message.Content
	switch {
	case choice.Message.Refusal != "" || choice.FinishReason == "content_filter":
		finish = types.FinishRefusal
		text = ""
	case choice.FinishReason == "stop":
		finish = types.FinishStop
	case choice.FinishReason == "length":
		finish = types.FinishMaxTokens
	default:
		fail(types.ClassTransient, errors.New("completion has an unknown finish reason"))
		return
	}
	version := result.Model
	if version == "" {
		version = p.profile.Version
	}
	use := p.usageFrom(result.Usage, keyID, version)
	if use == nil {
		var tally textTally
		tally.add(text)
		use = p.estimatedUsage(req, keyID, version, tally)
	}
	if use != nil {
		reclassifyMark(use, req)
	}
	if text != "" && !yield(types.ModelChunk{Kind: types.DeltaText, Delta: text}, nil) {
		return
	}
	if ctx.Err() != nil {
		yield(types.ModelChunk{}, context.Cause(ctx))
		return
	}
	yield(types.ModelChunk{Finish: finish, Usage: use}, nil)
}
