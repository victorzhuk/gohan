# ADR-0193: Langfuse prompt and dataset adapter

Date: 2026-11-17
Status: Proposed (m4-langfuse-prompts)

## Context

The telemetry contract declares versioned prompt lookup, embedded fallback, and a Langfuse adapter. It names an `evals.Sink` for score export. The shipped evaluation path instead uses `types.RecordSink` and `types.SignalEval` records. The release contract requires evaluation provenance and pinned datasets. The skills contract classifies remote skills as untrusted.

## Decision

Place the declared prompt port in `core/types` and resolution policy in `std/telemetry`. Resolve references with a TTL cache, required embedded fallback, and sticky session-hash variant selection. Preserve literal instructions.

`adapter/langfuse` implements the prompt source, an untrusted skill source, a dataset provider returning `[]evals.Case`, and `types.RecordSink` for evaluation export. Translate `ExportRecord.Eval` to the Langfuse ingestion API. Reject a destination that does not admit `SignalEval` with `types.ErrExportUnsupportedSignal`.

Amend ADR-0067's evals `Sink` name to `types.RecordSink`. This is a naming correction, not a new sink or record shape. The adapter uses the standard library `net/http` client because Langfuse has no Go SDK. OTLP telemetry remains in `adapter/otel`. ADR-0066's Langfuse SDK and OTLP evidence remains applicable. ADR-0145 supersedes its tracing-seam clause.

## Consequences

- A source outage uses the required embedded fallback and retains version attribution.
- Remote skill content remains subject to the skills trust and guard rules.
- Evaluation delivery follows the shipped record sink contract. Acceptance does not imply remote durability.
- No new evaluation sink or evaluation record shape is required.

## References

- `openspec/specs/telemetry/spec.md:54-67` declares the prompt port and names the sink amended here.
- `openspec/specs/telemetry/spec.md:637-654` defines the Langfuse preset and source-outage scenarios.
- `openspec/specs/skills/spec.md:36-46` defines remote skill trust and the Langfuse skill source.
- `openspec/specs/release/spec.md:53-60,169-175` defines dataset and evaluation provenance requirements.
- `core/types/telemetry_export.go:17-19,131-141,279-285` defines evaluation signals, records, and the record sink.
- `std/evals/online.go:124-130,745-750,782-791` binds and emits evaluation records.
- `docs/adr/0066-no-tracing-abstraction-of-our-own-the-otel-api-is-the-seam.md` records the OTLP and SDK evidence.
- `docs/adr/0067-promptsource-port-name-label-versioned-instruction-ttl.md` records the original prompt decision.
