# ADR-0241: Bound long-lived retention and stack process state

Status: proposed

## Decision

`Stack.Maintain` joins the handle surface and drives the sweep the `stores` contract already names: the tier purge through `stores.Sweep`, event expiry and finished-run eviction scoped to eligible runs under each tenant’s cutoff and legal holds and `postgres.Maintain`. Eviction is an optional interface on the runs store; a store without it is skipped. Evicted runs lose their operation-index aliases, and the event log forgets their windows and sequence state through the existing `EventEraser` surface, while a run that still exists keeps its sequence increasing across `Expire`.

Ordinary session `Delete` and `Purge` remove the removed sessions' run events and pending notices. Memory does it in the cascade; PostgreSQL deletes the rows inside the session-delete transaction.

`Stack.Close` releases the stack-keyed in-flight and shutdown registries. Conversations release run-end markers and title claims, and untrack a session whose input append fails. Each preset value creates one bulkhead registry that `Preset.Options` reuses, so the `MaxInFlight` bound is shared per profile and credential instead of per call.

## Consequences

No port method changes; `Stack` grows `Maintain` and `Close`, which the compatibility policy admits for handles. Custom runs stores work unchanged and opt into eviction by implementing the optional surface. The `docs/backlog.md` row "Remove events during ordinary session cascades" is consumed. Notices stay bounded by their session's Conversation retention rather than by dispatcher acks alone.
