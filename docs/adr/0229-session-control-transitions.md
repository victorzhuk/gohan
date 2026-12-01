# ADR-0229: Session control transitions

Status: accepted · Origin: v0.4.2 final review (2026-11-30)

## Decision

`Resume` consults control after the ownership check and fails with `ErrSessionHandedOff` under `ControlHuman`, leaving the token pending. `TakeOver` refuses before any effect on an empty subject, a session log without both control ports, a non-empty token without an expiry binding, and an unauthorized operator, in that order. Its effects then run as audit record, `ControlHuman` write, cancel signal, token expiry and lease wait. The control write is the commit point, and every later failure leaves a retry that converges.

`TakeOver`, `HandBack` and `OperatorSend` append their audit record before their first effect. The record goes to the decision audit bound in `ctx`, else to the stack's `AuditLog`; with neither there is no record. `SetControl` admits `ControlHandoffRequested` like `Send`, for the owner or `session:write`, and every other value only for the owner or `session:control`. The flow contract declares `SessionControlReader`, `SessionControlWriter` and `SessionController` as shipped and drops the three nonexistent `*Stack` methods. The PostgreSQL `Control` read takes no row lock.

## Context and evidence

In v0.4.2, `Resume` never read `SessionControlReader`. `TakeOver` signalled the run before checking the expiry binding and ran the seam preflight after the owner lookup, although ADR-0224 promised the reverse. A failed control write could leave a cancelled run with a consumed token under `ControlAgent`. Both stores required `session:control` for the driver's `ControlHandoffRequested` write, so a same-tenant writer's handoff ended as handed off while control stayed `ControlAgent`. The audit sink was context-only, nothing in production bound it, and the record followed the committed write. `Control` read through `FOR UPDATE`. The flow contract declared nonexistent `*Stack` takeover methods. Fail-closed audit was rejected because the shipped HTTP transport binds no decision audit and the other harness audits follow the same rule.

## Consequences

A takeover can no longer cancel a run or consume a token unless control has already moved to the human. A retry after a returned error is safe. A control write failure after audit leaves one `handoff_accepted` decision record and an unchanged session. Stacks with an `AuditLog` now record control transitions without a `ctx` binding, including `handoff_requested`. A `session:write` principal can set `ControlHandoffRequested` directly, a state it could already reach by running the agent. The control read that gates `Send`, `Continue` and `Resume` still precedes the lease, so a run that leases after a takeover's lookup is missed, as before.
