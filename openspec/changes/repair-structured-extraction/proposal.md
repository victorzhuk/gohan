# Proposal

## Why

Extraction declares bounds twice and enforces them inconsistently. The schema generator reads `min`/`max` field tags (`bounds` in `core/types/tool_schema.go`) while the app-side validator reads a parallel `bounds` tag (`checkFieldBounds` in `std/structured/validate.go`), so a bound can reach the provider schema without ever being checked after decode. The tool-arguments fallback validates nothing else: `enum` and `pattern` from the same tags are never enforced app-side, and the OpenAI tool definition is not marked `strict` (`adapter/openai/request.go`), although the strict-schema scenario already demands it. One shared `Out` value is reused across repair attempts (`Extract` in `std/flow/extract.go`), so fields a failed attempt set leak into the next. Refusal detection is a substring match over every string in the value (`findRefusal`), which false-positives on legitimate content. A `FinishRefusal` chunk is ignored while the recipe drains the stream. `ReasonFirst` moves the schema into an `Extra` key no provider implements (`std/structured/reason_first.go`), silently dropping the constraint.

## What Changes

- Make the `min`/`max` field tags the single bounds source: the validator enforces them after decode for numeric values and for string, slice and map lengths. The `bounds` tag is removed.
- Enforce `enum` and `pattern` from the same field tags app-side, against the effective schema (a `WithSchema` override when pinned, otherwise the tag derivation) on both the constrained and the tool-arguments fallback path. Mark the fallback tool definition `strict: true` and check required and unknown keys locally before typed decode.
- Decode every repair attempt into a fresh `Out`; a failed attempt leaks nothing.
- Classify refusals by exact whole-string match — trimmed, case-folded, trailing punctuation ignored — against the enumerated frozen phrase set, and refuse the extraction when the stream ends `FinishRefusal`.
- Remove `ReasonFirst`; a constrained request always carries its schema in `ResponseSchema`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `structured-output`: one bounds tag source enforced after decode, enum and pattern validated app-side against the effective schema, fresh decode per repair attempt, exact refusal matching, `FinishRefusal` honored, `ReasonFirst` removed.
- `build`: the `StructuredOutput` strategy set drops the `ReasonFirst` option (strategy-contract edit carried in this change's delta, superseding the ADR-0072 clause).

## Impact

`std/structured` and `std/flow` change; the OpenAI tool definition gains the strict flag. The `ReasonFirst` type and the `bounds` tag are removed; `std/flow/judge.go` and the examples move to `min`/`max` tags. The `build` strategy table loses its `ReasonFirst` mention through this change's `build` delta. Both removals affect existing v0 consumers and require a Breaking changelog entry with migration instructions.
