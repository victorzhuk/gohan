# Design

## Context

`std/evals.Import` accepts a recorded history and requires a redactor. It returns a slice of cases. The release contract instead describes a session identifier and a single case. Feedback is stored separately from history, and operator replies use assistant roles with operator origins.

## Goals

- Import cases from named feedback with redacted corrections and score provenance.
- Exclude operator turns by default and permit explicit inclusion.
- Align the documented import signature and score metric labels with the intended contract.

## Decisions

**5. Evals import (`m4-evals-import`).**

- `func FromFeedback(store stores.FeedbackStore, sessionID, name string) ImportOption` and `func IncludeOperator() ImportOption` extend the shipped `Import(ctx, stores.History, ...ImportOption) ([]Case, error)` (`std/evals/record.go:36`).
- `store.Feedback(ctx, sessionID)` reads feedback through the shipped `stores.FeedbackStore`. The import selects the entry whose `Feedback.Name` equals `name`. Operator turns are identified by `types.OriginOperator` (ADR-0127).
- Spec repair: `openspec/specs/release/spec.md:57-59` is corrected to the shipped `Import` shape. `gohan.eval.score` labels are reconciled to `{flow, variant, judge}` so `std/evals/record.go:87` carries `variant`.
- `Case.Tags` carries `feedback:<name>` for feedback provenance and `operator` when `IncludeOperator()` is set. No new `Case` field is added.

The two assigned scenarios already exist. This change proposes no new scenario IDs.

## Frozen contracts

The shipped signature remains `func Import(ctx context.Context, h stores.History, opts ...ImportOption) ([]Case, error)`. `FromFeedback(store stores.FeedbackStore, sessionID, name string) ImportOption` supplies the store and session ID. `IncludeOperator() ImportOption` enables operator turns. A production import still requires a redactor. Feedback corrections pass through that redactor before they become expected output. Feedback never enters model history. Operator content is identified through `types.OriginOperator`, not the assistant role alone. `Case.Tags` records `feedback:<name>` and, when the operator option is set, `operator`.

Assigned scenarios:

- `release.import-from-feedback`: WHEN named feedback has a correction, THEN the import returns a case with the redacted correction and score provenance.
- `release.import-skips-operator-turns`: WHEN a history contains operator turns and the import omits `IncludeOperator()`, THEN expected output excludes those turns and the trajectory ends at the last model turn before handoff.

## Risks

A role-only filter would mistake operator replies for model output. Redaction failures must not release unredacted corrections.

## Migration Plan

Sync the release delta and retain the existing scenario registrations. Implement the options and metric label correction without changing the shipped import signature. Existing callers retain the default operator exclusion.
