# Design

## Context

The telemetry spec declares the prompt port and fallback behavior. The shipped `Langfuse` convention maps prompt attributes, but no prompt source resolves them. `std/evals` exports evaluation records through `types.RecordSink`. The Langfuse adapter depends on the `std/skills` contract delivered by `m4-skills`.

## Goals

- Resolve versioned instructions without making a source outage block a run.
- Bind prompt versions to the existing Langfuse convention and audit trail.
- Provide prompt, skill, dataset, and evaluation integration without a vendor SDK.
- Preserve the shipped evaluation record and sink contracts.

## Decisions

**4. PromptSource (`m4-langfuse-prompts`).**

- The port lands in `core/types` exactly as `openspec/specs/telemetry/spec.md:55-65` declares it: `PromptSource interface { Prompt(ctx context.Context, name, label string) (Prompt, error) }` and `Prompt{Name, Label, Version, Text string}`.
- The resolver (TTL cache, required embedded fallback, sticky session-hash variant selection) lives in `std/telemetry`.
- `gohan.PromptRef{Name, Label}` plus the Build option `WithPromptSource(src)`; `AgentSpec.Instruction` accepts a literal or a `PromptRef`.
- `adapter/langfuse` implements `PromptSource` over the prompt-management HTTP API, a `SkillSource` returning `Untrusted` skills (`openspec/specs/skills/spec.md:41`), eval export through the shipped `types.RecordSink` (`core/types/telemetry_export.go:281`) and a dataset provider returning `[]evals.Case`. ADR-0193 amends ADR-0067's `evals.Sink` name to `types.RecordSink`; no new sink type is introduced. ADR-0066 stands: there is no Langfuse Go SDK, so the client is stdlib `net/http` and telemetry stays OTLP in `adapter/otel`.

The adapter implements `types.RecordSink` for evaluation records. It translates `ExportRecord.Eval` when `Signal` is `types.SignalEval` to the ingestion API. A destination that does not admit `SignalEval` fails with `types.ErrExportUnsupportedSignal`. The existing `std/evals` case type owns the dataset shape.

No new scenario IDs are proposed. The assigned scenarios are:

- `telemetry.langfuse-preset`: WHEN the Langfuse convention is active with content capture off, THEN the session, release and prompt version attributes appear without observation input.
- `telemetry.prompt-source-outage`: WHEN the source is unreachable and the cache is empty, THEN the run uses embedded fallback, stamps `version=fallback` and increments the fallback metric.

## Frozen contracts

The prompt port matches the telemetry contract exactly:

```go
type PromptSource interface {
	Prompt(ctx context.Context, name, label string) (Prompt, error)
}

type Prompt struct {
	Name     string
	Label    string
	Version  string
	Text     string
}
```

`types.RecordSink`, `types.ExportRecord`, and `types.EvalRecord` retain their shipped shapes. The resolver requires an embedded fallback. Remote skills remain `Untrusted` under the skills contract. Literal instructions remain supported.

## Risks

- A stale cache can retain an older prompt until its TTL expires. The resolved version remains attributable.
- Remote skills are untrusted and remain subject to the skills guards and manifest rules.
- Export acceptance does not establish remote durability. The existing sink lifecycle and delivery contracts apply.

## Migration Plan

Add the port and resolver before wiring the adapter. Preserve literal instructions and existing OTLP telemetry. Bind the assigned scenarios and synchronize the telemetry and release deltas at admission.
