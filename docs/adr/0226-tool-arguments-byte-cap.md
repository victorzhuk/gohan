# ADR-0226: Tool arguments carry a byte cap

Status: accepted · Amended by ADR-0230 (streamed fragments carry the same cap; the cap is a contract constant) · Origin: final grill (2026-11-30)

## Decision

`ValidateToolArgs` refuses arguments above `types.MaxToolArgsBytes` (1 MiB) before any other check and returns `ToolArgsError{Reason: "too_large"}`. The tool never runs.

## Context and evidence

`ValidateToolArgs` in `core/types/tool_args.go` buffered and decoded the full value with no size bound. Arguments are model-controlled input, so a single oversized call forced unbounded buffering and decoding before any rejection. 1 MiB sits far above legitimate tool payloads while bounding the per-call work.

## Consequences

Calls above the cap fail with reason `too_large` and surface as a `Failed(Permanent)` tool result. The tools spec records the bound as scenario `tools.args-size-limit`.
