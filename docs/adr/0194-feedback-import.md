# ADR-0194: Feedback import

Date: 2026-11-17
Status: Proposed (`m4-evals-import`)

## Context

The release contract describes feedback-derived cases and operator exclusion. The shipped importer accepts `stores.History` and returns `[]Case`, not a session ID and a single case. Its score metric registration lacks the specified `variant` label. Feedback lives in `stores.FeedbackStore` rather than history. Operator replies carry the takeover origin defined in ADR-0127.

## Decision

Add `func FromFeedback(store stores.FeedbackStore, sessionID, name string) ImportOption` and `func IncludeOperator() ImportOption` to `std/evals`. The option carries the store and session ID because `stores.History` holds neither. `store.Feedback(ctx, sessionID)` returns the entries and the import selects the one whose `Feedback.Name` equals `name`. Redact corrections before using them as expected output. Record provenance as `feedback:<name>` in `Case.Tags`, and `operator` when the operator option is set. Exclude operator turns by default. Identify them by `types.OriginOperator` and permit explicit inclusion.

Retain `func Import(ctx context.Context, h stores.History, opts ...ImportOption) ([]Case, error)` and correct the release contract to match it. Register `gohan.eval.score` with `flow`, `variant` and `judge` labels. No new `Case` field and no required store method are added.

## Consequences

Import callers retain the shipped signature and redaction requirement. Feedback-derived cases preserve correction privacy and score provenance. Metric consumers can distinguish variants. Operator content does not become model output by default.

## References

- `openspec/specs/release/spec.md:57-59` - feedback import, import signature and score labels.
- `openspec/specs/release/spec.md:109-151` - eval requirements and import scenarios.
- `std/evals/record.go:18-36,86-90` - import options, shipped signature and score registration.
- `core/stores/feedback.go:16-33` - feedback shape and store methods.
- `docs/adr/0127-human-takeover.md:5-7` - operator origin and authorship.
