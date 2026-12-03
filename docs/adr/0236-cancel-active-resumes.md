# ADR-0236: Cancel runs while they resume

Status: accepted

## Decision

`Runs.Signal` accepts `SignalCancel` in `Resuming` as well as `Running`. Other signals still require `Running`. Memory and PostgreSQL use the same rule.

A resume lease keeps the run in `Resuming` so recovery can replay its consumed checkpoint. Changing the state to `Running` to admit cancellation would lose that distinction. Admit cancellation at the mailbox instead. The lease holder receives it through the existing `Drain` path.

## Consequences

The `Runs` interface, stored states and mailbox bound do not change. No data migration is needed. Custom `Runs` implementations must accept `SignalCancel` in `Resuming` to support cancelling a resumed run.
