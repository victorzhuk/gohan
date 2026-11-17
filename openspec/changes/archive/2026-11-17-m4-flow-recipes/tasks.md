Risk depth: existing-service-strict.

## 1. Contracts

- [x] 1.1 Register the delta's scenario ids in `openspec/scenarios.json` as proposed with `origin: "m4-flow-recipes"` and `deferred_to: "M4"`. Regenerate `docs/design/types.md`. Sync the `flow` and `context` deltas. Correct the flow Contract implementation table to match the delta. Verify `openspec validate m4-flow-recipes --strict` and `task spec:types`.
  Acceptance: all eight proposed ids are registered. Strict validation and the types check pass.
- [x] 1.2 Freeze the recipe signatures, prompt field and policy source shapes. Review them against the frozen contract and shipped fan-out constructors.
  Acceptance: the shapes match the design. Existing required port methods and fan-out signatures remain unchanged.

## 2. Behavior

- [x] 2.1 Implement routing and sequential composition.
  Acceptance: `flow.route-selects-subflow` and `flow.pipeline-sequential-composition` pass, including unknown routes and error propagation.
- [x] 2.2 Implement governed retrieval.
  Acceptance: `flow.rag-retrieval-guarded` passes and checks the ReadOnly tool call and `StageToolResult` guard.
- [x] 2.3 Implement scoring and bounded refinement.
  Acceptance: `flow.judge-decider-score` and `flow.refine-iteration-cap` pass, including refusal of nonpositive caps.
- [x] 2.4 Bind quarantine provenance coverage.
  Acceptance: `flow.quarantine-origins` passes for returned and recorded origins.
- [x] 2.5 Add `Compaction` to `core/chains.PromptSet`. Implement `PromptSummaries` and the policy source.
  Acceptance: `context.summarize-prompt-from-promptset` and `context.summarize-policy-source` pass. A nil summary source returns an error. A nil policy source retains caller-driven behavior. Guard and audit rules remain unchanged.

## 3. Integration

- [x] 3.1 Run all assigned scenarios and check concurrent composition with the race detector.
  Acceptance: all eight assigned scenarios pass. The race check passes for affected packages.
- [x] 3.2 Verify `task lint`, `task spec`, `task test` and `task api:check`. Add an `[Unreleased]` changelog entry.
  Acceptance: all four targets pass. The changelog covers the recipes and summarize configuration.
