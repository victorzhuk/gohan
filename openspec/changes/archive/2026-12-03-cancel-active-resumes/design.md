# Design

## Context

The resume lease keeps the run in `Resuming` so recovery can replay its consumed checkpoint. The mailbox currently treats that state as inactive, even when the session run finder returns the run.

## Decisions

- Admit cancel in both active states at the mailbox boundary. Keep `Resuming` until the existing transition so recovery can replay the checkpoint.
- Keep steer and the existing queue bound unchanged. Apply the same predicate in the memory and PostgreSQL stores. No state transition, method, or migration is needed.
- Extend the existing cross-pod conformance scenario with a resume lease. Drive the consumer regression through `Resume` and `Cancel` on a store without a session run finder.

## Verification

Run the focused driver and mailbox tests. Exercise the shared store scenario against PostgreSQL in the full conformance lane. CI must pass for the release commit before the tag is pushed.
