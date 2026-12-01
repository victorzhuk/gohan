# ADR-0230: Streamed tool arguments carry the byte cap

Status: accepted · Amends ADR-0226 · Origin: v0.4.2 final review (2026-11-30)

## Decision

`types.MaxToolArgsBytes` is a contract constant, not a std policy value: the tools spec prescribes it, `types.ValidateToolArgs` in the floor enforces it first, and no option raises it, like `InlineBlobBytes`. The provider adapters that buffer argument fragments (`adapter/openai`, `adapter/anthropic`) apply the same cap while they accumulate: a call whose fragments exceed it ends the stream with `ModelError{Class: ClassPermanent}`, and no `ToolUse`, finish or usage follows. Both adapters pin root v0.4.2, the first published version that carries the constant. Their usage estimate reads a tally of length, non-ASCII bytes and first non-space byte instead of the streamed text.

## Context and evidence

ADR-0226 claimed the cap bounds buffering, but it applied only when the complete set reached core. `adapter/openai/stream.go` appended every fragment and `adapter/anthropic/stream.go` wrote every `partial_json` into a builder, so a hostile endpoint grew the heap without a bound. `adapter/openai` also kept the whole text and reasoning only to estimate usage.

## Consequences

A stream stops at the first fragment past the cap of one call. A model that produces a well-formed call above 1 MiB now fails the run with a model error instead of receiving a `too_large` tool result; the adapters already end the stream for malformed arguments, so both refusals follow one rule, and core's check remains for every other `Model` and hand-written `Tool`. The volume of text and the number of calls in a batch stay bounded only by the provider's `MaxTokens`. Each adapter carries one `textTally`: they are separate modules pinned to a published root with no incremental text rule, and `model.usage-estimate-parity` pins the replica to `tokens.Heuristic`.
