# Tasks

## 1. Decision record and deltas

- [ ] 1.1 Write `docs/adr/0261-telemetry-cache-version-label.md` (numbering follows 0260) and sync the `telemetry` and `chains` deltas: allow-list admits `version` on cache-hit metrics; chains failover parenthetical matches `class`, `target`. Register `telemetry.cache-hit-version-label` in `openspec/scenarios.json`.

## 2. Settlement and accounting fixes

- [ ] 2.1 Keep Unknown verification entries recheckable (`std/verify.go:48-61`); recovery and terminal reconciliation settle the effect once authoritative state is available (`core/recover.go:321-326`, `core/drive_turn.go:1910-1925` read-only); the uncertainty scan reports the entry until settled. Extend `std/journal_shield_repair_test.go:235-264` with a later conclusive check. Witness `tools.verify-unknown-recheck` (std-5).
- [ ] 2.2 Exclude the post-`CacheBreak` suffix from the cached-prefix estimate (`std/assembly.go:274,495-514`); providers without cache counters charge only the cached prefix (`core/chains/limits.go:653-666` read-only). Witness `cache.prefix-suffix-excluded` (std-6).
- [ ] 2.3 Count retained destination records in Flush and Shutdown (`std/telemetry/spool_delivery.go:660-680,853-887,1057-1060`); update `spool_regression_test.go:391-413` to assert the Shutdown count. Witness `telemetry.spool-retained-drain-count` (std-7).
- [ ] 2.4 Charge usage reported on a terminal error chunk before retrying (`std/evals/online.go:686-701,717-738`). Witness `release.judge-error-usage-charged` (std-8).
- [ ] 2.5 Compare integer fields and declared bounds exactly (`std/structured/validate.go:193-221`); 9007199254740993 fails `max:"9007199254740992"`. Witness `structured-output.int-bounds-exact` (std-9).
- [ ] 2.6 Admit `version` on cache-hit metrics through registration and emission (`std/telemetry/metrics.go:86-93,196-197,269-270`); reject it on other metrics. Witness `telemetry.cache-hit-version-label` (specs-tooling-1).

## 3. Integration check

- [ ] 3.1 Register the six scenario IDs in `openspec/scenarios.json` (confirm namespace uniqueness), regenerate `docs/design/types.md`, run `just lint`, `just spec`, `just test`, and the focused `-race` suites; record revision, commands, exit statuses.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
