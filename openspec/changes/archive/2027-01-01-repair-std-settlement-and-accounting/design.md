# Design

## Context

Wave 3 repaired the primary spool, Online, cache, and policy paths. Grill 6 found five adjacent settlement/accounting seams plus a label policy mismatch the Wave 3 scope note admitted as deferred ("raw telemetry sinks receive version; registration and export require separate spec and ADR"). This change closes that deferral and the five seams.

## Decisions

- **Recheckable Unknown (std-5):** an Unknown verification entry is not a completed settlement; later reads re-run the verifier when authoritative state is available, and recovery/terminal reconciliation settle the effect. The uncertainty scan still reports the entry until settled.
- **Cached-prefix estimate scope (std-6):** the estimate covers only messages up to the final `CacheBreak`; history, turn blocks, and new input after the break are excluded. Providers with cache usage counters keep using reported counters. The fix lands in `std/assembly.go`; `core/chains/limits.go` belongs to `repair-core-recovery-followups` and is read-only here.
- **Retained drain accounting (std-7):** Flush and Shutdown count durable records awaiting delivery, including `BacklogRetain` destinations whose registration was removed; a retained backlog cannot report zero unresolved work.
- **Judge error usage (std-8):** `callJudge` reads usage from a terminal error chunk before returning, so retries debit the window budget and evaluation record.
- **Exact integer bounds (std-9):** integer fields and declared bounds compare as integers (json.Number/int64), never float64; `Partial` keeps its exact decode.
- **Cache-hit version label (specs-tooling-1/2):** ADR-0261 extends the telemetry allow-list with `version` bounded to cache-hit metrics carrying the cached prompt version; registration and emission admit it there and reject it elsewhere. The chains failover parenthetical aligns to `class`, `target` (endpoint key as the value of `target`); code already matches.

## Verification

Focused `-race` witnesses per finding (`timeout 2m go test -timeout 2m -race -p 2 -parallel 2 ./std/...` scoped to the touched packages), then `just lint`, `just spec`, `just test`. Driver-requested witnesses: Unknown-to-settled verification, cache usage excluding the suffix, retained spool drain counts, failed judge usage, exact integer bounds, version label through registration.
