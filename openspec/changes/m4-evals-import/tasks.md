Risk depth: existing-service-strict.

## 1. Contracts

- [ ] 1.1 Reconcile the delta's scenario IDs in `openspec/scenarios.json`. Register any new IDs as proposed with `origin: "m4-evals-import"` and `deferred_to: "M4"`. This delta introduces none. Preserve the existing registrations. Regenerate `docs/design/types.md` and sync the release delta. Correct the release Contract's import examples and signature to match the delta. Verify `openspec validate m4-evals-import --strict` and `task spec:types`.
  Acceptance: Existing registrations remain intact. Strict validation and `task spec:types` pass.
- [ ] 1.2 Freeze the option shapes, feedback access, case provenance, operator-origin handling and metric labels against the frozen contract.
  Acceptance: Review confirms the shipped `Import(ctx, stores.History, ...ImportOption) ([]Case, error)` signature, the `FromFeedback(store stores.FeedbackStore, sessionID, name string)` and `IncludeOperator()` option shapes, `feedback:<name>` and `operator` provenance tags in `Case.Tags`, and no required store method additions.

## 2. Behavior

- [ ] 2.1 Implement named feedback import, correction redaction and score provenance through `stores.FeedbackStore`.
  Acceptance: `release.import-from-feedback` passes with the redacted correction and score provenance.
- [ ] 2.2 Exclude operator turns by default and support explicit inclusion. Preserve the trajectory boundary at handoff.
  Acceptance: `release.import-skips-operator-turns` passes. An explicit `IncludeOperator()` case includes operator turns.
- [ ] 2.3 Correct the import contract and register `gohan.eval.score` with `flow`, `variant` and `judge` labels.
  Acceptance: The documented signature matches the shipped function. The score metric registration contains all three labels.

## 3. Integration

- [ ] 3.1 Run the assigned scenarios and exercise feedback-store and redaction errors.
  Acceptance: `release.import-from-feedback` and `release.import-skips-operator-turns` pass. Errors do not expose unredacted corrections.
- [ ] 3.2 Run `task lint`, `task spec`, `task test` and `task api:check`. Add an `[Unreleased]` changelog entry.
  Acceptance: All four targets pass. The changelog describes the import options and metric label correction.
