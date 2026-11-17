# context delta

## ADDED Requirements

### Requirement: Compaction prompt belongs to PromptSet

`chains.PromptSet` MUST include `Compaction string`. `std.DefaultPrompts` MUST provide the canonical compaction instruction. `PromptFields` MUST include the field in prompt accounting. `std/context` MUST provide the prompt-backed summary source:

```go
type SummaryModel func(context.Context, SummaryRequest) ([]types.Block, error)

type SummaryRequest struct {
    Instruction string
    History     stores.History
    Profile     types.ModelProfile
}

func PromptSummaries(set chains.PromptSet, call SummaryModel) SummarySource
```

`PromptSummaries` MUST pass `set.Compaction` as the request instruction. A nil summary source MUST remain inert: `Compact` MUST return an error. Existing guarded and audited compaction rules MUST remain in force.

#### Scenario: summarize uses PromptSet compaction prompt
ID: `context.summarize-prompt-from-promptset`
- WHEN `PromptSummaries` invokes its model callback
- THEN its request instruction is `set.Compaction` and prompt accounting includes that field

### Requirement: Profile-specific summarize policy

`std/context` MUST provide the following policy and source:

```go
type SummarizePolicy struct {
    TargetTokens int
    KeepRecent   int
}

type SummarizePolicySource interface {
    SummarizePolicy(ctx context.Context, p types.ModelProfile) (SummarizePolicy, error)
}
```

`WithSummarizePolicySource(src)` MUST configure the policy source. The source MUST receive the selected model profile. Its policy MUST determine the token target and recent-message retention. A nil policy source MUST preserve caller-driven behavior. Safe compaction boundaries, guards and audit rules MUST remain in force.

#### Scenario: summarize policy follows profile
ID: `context.summarize-policy-source`
- WHEN a policy source returns a token target and recent-message retention for the selected profile
- THEN summarization uses that policy while preserving safe boundaries, guards and audit. A nil policy source retains caller-driven behavior.
