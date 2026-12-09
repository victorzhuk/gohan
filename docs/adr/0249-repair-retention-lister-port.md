# ADR-0249: Repair the retention lister port

Status: accepted

## Decision

`stores.SessionRetentionLister` keeps the method set it shipped with in v0.4.5: `RetentionSessions` alone. Commit `e5cc7bd` added `RetentionSession` to that port, which broke every consumer implementer at compile time.

The single-session read moves to the new optional port `stores.SessionRetentionReader`, found by type assertion in `Stack.Maintain`. A session log without it is skipped for run eviction whole: the eviction pair is not wired and no error is raised. Session purges, event expiry and backend maintenance run unchanged.

Two alternatives are rejected. Failing the sweep would stop purge, event expiry and backend maintenance for the whole stack. Falling back to the sweep-time listing would judge holds, pins, archives and fresh activity from a snapshot taken before selection, which the mutation-time recheck exists to prevent.

## Consequences

Consumer session logs compile unchanged against the published port. A store that supports eviction and event erasure but not the single read gets no run eviction and no error, so its finished runs and their records grow until the log implements the reader. The spec states that behavior in `stores.eviction-requires-session-read`, and `docs/design/compatibility.md` records the optional surface.

The v1 surface gains one optional port and loses nothing. ADR-0241's "No port method changes" holds again.
