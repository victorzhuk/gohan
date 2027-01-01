# Proposal

## Why

Grill 6 found 4 high defects in the declarative flow runtime (`std/flow/defrun.go`) and definition admission (`core/definition_options.go`): external listen delivery is dropped on Resume and Recover, journal call IDs collide across runs and try branches, a nested definition cannot call a tool declared only by the child, and recursive `CallFlow` graphs bypass workflow bounds. Full evidence: [review-2027-01-01-grill6-findings.md](../../../docs/design/review-2027-01-01-grill6-findings.md), std-1..std-4.

Findings owned here: `std-1`, `std-2`, `std-3`, `std-4`. All `[new]`; no backlog rows promoted.

## What Changes

- `std/flow/defrun.go`: route external listen delivery through Resume and Recover, not only `AgentRun.Input` (std-1); compose journal call IDs with run identity and a try-branch discriminator so later runs and catch branches cannot replay stale effects (std-2).
- `core/definition_options.go`: bind tools reachable through `CallFlow` so a child-declared tool is admitted for the nested definition (std-3); reject cyclic `CallFlow` graphs at admission and bound recursive invocation depth (std-4).
- `docs/adr/0262-declarative-replay-bounds.md`: record the admission cycle-rejection rule and depth bound.
- `openspec/specs/runtime/spec.md` delta: one ADDED requirement for cycle rejection at admission.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `runtime`: CallFlow admission rejects cyclic graphs (new normative rule, ADR-0262). std-1..std-3 restore existing contracts without spec changes.

## Impact

- Affected specs: `runtime` (1 delta).
- Affected code: `std/flow/defrun.go`, `core/definition_options.go`. `std/journal.go` and `std/verify.go` are read-only here (owned by `repair-std-settlement-and-accounting`); `core/recover.go` and `core/resume.go` are read-only here (owned by `repair-core-recovery-followups`).
- Shared surfaces: `openspec/scenarios.json`, `docs/design/types.md`, `CHANGELOG.md` through the integration writer.
