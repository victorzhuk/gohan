# ADR-0224: TakeOver requires the control seam

Status: accepted · Origin: final grill (2026-11-30)

## Decision

`TakeOver` requires a session log that implements both `SessionControlWriter` and `SessionControlReader` and refuses before any effect when either port is absent: `errControlWriterMissing` names a log without `SetControl`, `errControlReaderMissing` one without `Control`. The precondition runs after the empty-subject check and before the owner lookup, cancellation, token expiry and writes. ADR-0229 moved it ahead of operator authorization: that authorization is the lookup, so the earlier sentence could not hold on both sides.

## Context and evidence

PostgreSQL `SessionLog` stored `Control` in its meta payload but implemented neither port. `TakeOver` cancelled the live run and expired the pending token, then failed in `setControl` (`core/session_takeover.go`), leaving the run cancelled with control still `ControlAgent`. The grill round of 2026-11-30 recorded the gap; the PostgreSQL adapter ships both optional ports alongside this decision.

## Consequences

A session log that cannot persist control state can no longer half-apply a takeover. The memory log implements both ports, so default conversations are unchanged; a custom log must implement both optional ports or keep `TakeOver` unreached on its conversations.
