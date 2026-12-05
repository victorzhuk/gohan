# ADR-0239: Repair structured extraction

Status: accepted

## Decision

The `min`/`max` field tags are the single bounds source: `SchemaBuilder` renders them and `Validate` enforces them after decode, as value bounds for numbers and length bounds for strings, slices and maps. The parallel `bounds` tag is removed. `Validate` also enforces `enum` and `pattern` from the same tags, and the OpenAI fallback tool definition carries `strict: true`, and the decoder checks required and unknown keys locally before typed decode. Every repair attempt decodes into a fresh value. Refusal classification matches whole string values exactly against the frozen phrase set, and a stream ending `FinishRefusal` refuses the extraction. `ReasonFirst` is removed: a constrained request always carries its schema in `ResponseSchema`. This decision supersedes the `ReasonFirst` clause of ADR-0072 ("`ReasonFirst` option, default on for `Agentic`"): the option and its default are removed, `Explain` reports the constrained strategy actually selected, and the `build` strategy table loses the option mention through this change's `build` delta.

Numeric fields render enum tag values as JSON numbers. Extraction compares schema numbers by exact value, including in pinned schemas.

## Consequences

The bounds, enums and patterns declared for the provider schema are the ones enforced app-side; the two tag dialects can no longer drift apart. A failed repair attempt no longer leaks fields into the next. Legitimate strings that merely contain a refusal phrase stop false-positive classification. Deleting `ReasonFirst` and the `bounds` tag breaks existing v0 callers and requires a Breaking changelog entry under the compatibility policy; the only in-repo `bounds` callers are `std/flow/judge.go` and the examples. The `build` strategy table loses the `ReasonFirst` mention through this change's `build` delta, superseding the ADR-0072 clause.
