## ADDED Requirements

### Requirement: Tree-wide MaxTotalTokens accounting

The `subflows` budget-scope rules MUST list `MaxTotalTokens` alongside `MaxCost` and `MaxSandboxSeconds` as a per-tree limit shared across parent and descendant runs, while `MaxTurns` and `MaxToolCalls` remain per run.

#### Scenario: Subflow scope table includes MaxTotalTokens
ID: `subflows.max-total-tokens-per-tree`
- **WHEN** a parent run with `MaxTotalTokens` invokes a child flow
- **THEN** both parent and child consume the same tree token budget as declared in `limits` and `subflows`
