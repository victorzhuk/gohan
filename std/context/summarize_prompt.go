package context

import (
	"context"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// SummaryModel renders one summary call: the PromptSet compaction
// instruction, the newly covered history and the profile in, summary
// blocks out.
type SummaryModel func(context.Context, SummaryRequest) ([]types.Block, error)

// SummaryRequest carries what one summary call needs.
type SummaryRequest struct {
	Instruction string
	History     stores.History
	Profile     types.ModelProfile
}

// PromptSummaries adapts a SummaryModel into a SummarySource that
// delivers the PromptSet's Compaction instruction. A nil model returns a
// nil source, which stays inert: Compact refuses without a summary source.
func PromptSummaries(set chains.PromptSet, call SummaryModel) SummarySource {
	if call == nil {
		return nil
	}
	return func(ctx context.Context, h stores.History, p types.ModelProfile) ([]types.Block, error) {
		return call(ctx, SummaryRequest{Instruction: set.Compaction, History: h, Profile: p})
	}
}
