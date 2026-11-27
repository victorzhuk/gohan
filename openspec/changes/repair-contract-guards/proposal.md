# Guard tool, stream and store contracts

## Why

`NewTool` silently picks the least guarded effect. An errored result can report success. Lease inspection can hide store errors. Direct resume checks an unused listing capability. Negative stream capacity is not refused.

## What Changes

- Require `WithEffect` in `core/tool.go:NewTool` and migrate callers.
- Refuse errored `Succeeded` results in `core/tool_new.go:outBlocks`.
- Trust the runs store's `RunForSession` liveness decision while matching local run IDs.
- Remove the `ResumeReadyLister` assertion from direct `Resume`, not recovery.
- Add an optional error-returning lease probe to memory and PostgreSQL runs and their lease-sensitive session operations.
- Reject negative `WithStreamBuffer` values through `Build`.
- Remove the unused stack argument from both graph constructors and require a principal before graph invocation.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tools`, `flow`, `suspension`, `stores`, `streams`: explicit effects, valid results, graph constructors, lease inspection, direct token operations and stream capacity.

## Impact

ADR-0219 records contract hardening and supersedes ADR-0145's direct-resume listing clause. Conditional token consumption and recovery listing remain. Explicit effects and negative capacity refusal change v0 behavior. The lease probe is optional and frozen ports do not grow.
