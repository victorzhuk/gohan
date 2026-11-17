# Proposal

## Why

The telemetry contract declares versioned prompt sources, but the Go port and resolver are not shipped. The Langfuse convention exists without the prompt, skill, and dataset adapter. The telemetry contract also names an eval sink that does not match the shipped export port.

## What Changes

- Add the declared `PromptSource` and `Prompt` types to `core/types`.
- Resolve prompt references through a TTL cache with embedded fallback and sticky session selection.
- Add the Langfuse HTTP adapter for prompts, untrusted skills, datasets, and evaluation export.
- Bind the existing Langfuse convention to prompt version attribution.
- Use `types.RecordSink` as the evaluation export seam without adding a sink type.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `telemetry`: prompt resolution, the Langfuse adapter, and evaluation export.
- `release`: evaluation export through the existing record sink and Langfuse dataset access.

## Impact

The change adds an optional core prompt surface, a resolver in `std/telemetry`, and `adapter/langfuse`. The adapter depends on `m4-skills` for `SkillSource`. `adapter/otel` retains OTLP telemetry delivery. ADR-0193 records the adapter boundary and amends ADR-0067.
