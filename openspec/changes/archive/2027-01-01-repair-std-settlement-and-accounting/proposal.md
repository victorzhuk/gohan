# Proposal

## Why

Grill 6 found 5 settlement/accounting defects in std policies after Wave 3, plus a telemetry label policy mismatch: one inconclusive Verify blocks later authoritative checks, prefix cache charges the uncached suffix at cache rates, spool drain reports omit retained destination records, online judge retries do not charge usage reported on terminal errors, structured validation rounds large integers across declared bounds, and the cache-hit `version` label cannot reach sinks through the registered telemetry path. The chains failover label parenthetical also disagrees with the telemetry allow-list. Full evidence: [review-2027-01-01-grill6-findings.md](../../../docs/design/review-2027-01-01-grill6-findings.md), std-5..std-9 and specs-tooling-1/2.

Findings owned here: `std-5`, `std-6`, `std-7`, `std-8`, `std-9`, `specs-tooling-1`, `specs-tooling-2`. All `[new]`; no backlog rows promoted.

## What Changes

- `std/verify.go`, `std/journal.go`: an Unknown verification entry stays recheckable so recovery and terminal reconciliation can settle the effect once authoritative state is available (std-5).
- `std/assembly.go`: exclude the post-`CacheBreak` suffix from the cached-prefix estimate so providers without cache usage counters do not charge uncached history and turn input at cache rates (std-6). Fix stays in `std/assembly.go`; `core/chains/limits.go` is read-only here.
- `std/telemetry/spool_delivery.go`: Flush and Shutdown count retained destination records, not only registered delivery workers (std-7).
- `std/evals/online.go`: charge usage reported on a terminal error chunk before retrying a judge attempt (std-8).
- `std/structured/validate.go`: compare integer fields and declared bounds exactly, without float64 rounding (std-9).
- `std/telemetry/metrics.go`: admit `version` on cache-hit metrics through registration and emission (specs-tooling-1).
- `docs/adr/0261-telemetry-cache-version-label.md`: record the cache-hit `version` allow-list extension and the chains failover parenthetical alignment.
- `openspec/specs/telemetry/spec.md` and `openspec/specs/chains/spec.md` deltas: allow-list extension and editorial label-set alignment.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `telemetry`: the label allow-list admits `version` on cache-hit metrics (ADR-0261).
- `chains`: the failover label parenthetical matches the telemetry allow-list (`class`, `target` carrying a bounded profile or endpoint key).

## Impact

- Affected specs: `telemetry`, `chains` (2 deltas).
- Affected code: `std/verify.go`, `std/journal.go`, `std/assembly.go`, `std/telemetry/`, `std/evals/online.go`, `std/structured/validate.go`. `core/chains/limits.go`, `core/recover.go`, `core/drive_turn.go`, `core/stores/` are read-only here.
- Shared surfaces: `openspec/scenarios.json`, `docs/design/types.md`, `CHANGELOG.md` through the integration writer.
