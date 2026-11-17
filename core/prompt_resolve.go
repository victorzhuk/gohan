package gohan

import (
	"context"
	"fmt"

	"github.com/victorzhuk/gohan/core/types"
)

// resolvePrompt resolves the flow's prompt reference once at run start and
// returns the context carrying the resolved identity plus the instruction
// blocks the run assembles. A flow without a reference returns ctx and nil
// unchanged. Fallback policy lives in the bound source (std/telemetry
// resolver); a raw source that errors fails the run start.
func (s *Stack) resolvePrompt(ctx context.Context, cfg *resolvedNativeConfig, sessionID string) (context.Context, []types.Block, error) {
	if cfg.promptRef == nil {
		return ctx, nil, nil
	}
	info, ok := types.RunInfoFrom(ctx)
	if !ok {
		info = types.RunInfo{SessionID: sessionID}
	}
	p, err := s.promptSource.Prompt(ctx, cfg.promptRef.Name, cfg.promptRef.Label)
	if err != nil {
		return ctx, nil, fmt.Errorf("flow %q: prompt %q: %w", cfg.flow, cfg.promptRef.Name, err)
	}
	if p.Text == "" {
		return ctx, nil, fmt.Errorf("flow %q: prompt %q resolved empty text", cfg.flow, cfg.promptRef.Name)
	}
	info.PromptName = p.Name
	if info.PromptName == "" {
		info.PromptName = cfg.promptRef.Name
	}
	info.PromptVersion = p.Version
	return types.WithRunInfo(ctx, info), []types.Block{types.Text{Text: p.Text}}, nil
}
