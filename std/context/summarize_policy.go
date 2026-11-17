package context

import (
	"context"

	"github.com/victorzhuk/gohan/core/types"
)

// SummarizePolicy shapes one Compact run. TargetTokens bounds the source
// output when an estimator is configured; KeepRecent retains the newest
// newly covered messages verbatim in the composed summary.
type SummarizePolicy struct {
	TargetTokens int
	KeepRecent   int
}

// SummarizePolicySource resolves the policy for one compaction from the
// profile.
type SummarizePolicySource interface {
	SummarizePolicy(ctx context.Context, p types.ModelProfile) (SummarizePolicy, error)
}

// WithSummarizePolicySource declares the policy source. Without one
// Compact keeps caller-driven behavior unchanged.
func WithSummarizePolicySource(src SummarizePolicySource) SummarizeOption {
	return func(s *Summarize) { s.policySource = src }
}
