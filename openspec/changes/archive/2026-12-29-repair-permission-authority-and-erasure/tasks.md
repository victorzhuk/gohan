# Tasks

## 1. Decision record

- [x] 1.1 Record authority, legacy verdict decoding, optional fencing, and escalation policy in `docs/adr/0253-permission-authority-and-erasure.md`.

## 2. Permission gate and policy hardening

- [x] 2.1 Reject invalid decision confidence, default invalid confidence thresholds to `1`, and keep standing grants from overriding a decider outage. Verify `permission.invalid-confidence-asks` and `permission.decider-error-beats-grant` with `timeout 2m go test -timeout 2m -race -p 2 ./core/permission/...`.
- [x] 2.2 Enforce `SeparateFromOriginator` across all risk tiers and require a non-empty subject for owner fallback. Give each escalation a positive step and synchronize queue operations. Drop settled tokens and zero-count pending entries. Verify with `timeout 2m go test -timeout 2m -race -p 2 ./std/permission/...`.

## 3. Resume discriminator, replay auth, and tool uniqueness

- [x] 3.1 Distinguish `Continue()` from `Approve()` and preserve the verified decision principal through chained resume and recovery. Verify `suspension.continue-cannot-approve` and `flow.chained-resume-keeps-approver` with `timeout 2m go test -timeout 2m -race -p 2 ./core -run 'TestResume|TestChained|TestSuspension|TestSubflowsChain'`.
- [x] 3.2 Authorize idempotent replay before returning events. Reject added tool names that duplicate a base or added tool. Verify `flow.idempotency-replay-authorized` and `flow.duplicate-tool-rejected` with targeted `-race` tests under `./core`.

## 4. Control and takeover fencing

- [x] 4.1 Fence takeover against competing lease admission and preempted recovery. Use conditional handoff updates or a same-Stack fallback. Verify `flow.takeover-fences-admission`, `flow.handoff-conditional-control`, and `flow.preempted-respects-human-control` with targeted `-race` tests under `./core`.

## 5. Erasure completeness, authorization, redaction, and residency

- [x] 5.1 Require `types.ScopeSessionErase` or same-tenant self-erasure. Preflight deletion targets and fence generation-aware completion. Verify `identity.erase-requires-dedicated-scope`, `redaction.erasure-preflights-all-stores`, and `redaction.erasure-generation-fenced` with targeted `-race` tests under `./core` and `./core/stores`.
- [x] 5.2 Apply configured redaction to native durable history and checkpoint writes. Validate all regional stores and effective conversation overrides. Verify `redaction.native-history-and-checkpoint` and `redaction.residency-checks-all-stores` with targeted `-race` tests under `./core`.

## 6. Integration check

- [x] 6.1 Register all 16 scenarios. Regenerate `docs/design/types.md`. Verify with `timeout 5m go test -timeout 5m -race -p 2 -parallel 2 ./core/... ./std/permission/...` and `task lint`, `task spec`, and `task test`. Remove the five consumed backlog rows after archive.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
