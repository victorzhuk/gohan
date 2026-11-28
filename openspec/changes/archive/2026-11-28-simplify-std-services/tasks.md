# Tasks

## 1. Contracts and decisions

- [x] 1.1 Add the changelog entry under [Unreleased].

## 2. Telemetry admission

- [x] 2.1 Share equivalent pure attribute admission and redaction logic in `std/telemetry/{export,spool}.go`. Preserve diagnostics, options and forbidden dimensions.

## 3. Telemetry delivery

- [x] 3.1 Preserve each spool operation's durability ordering, crash recovery and post-rename errors. Keep drain, close and delivery transitions at their existing owners.

## 4. Recipes and evals

- [x] 4.1 Preserve recipe error timing at invocation.
- [x] 4.2 Extract only a locked predicate in `std/evals/online.go:Evaluate`. Keep capacity, budget, `Unknown`, worker reservation, `wg.Add` and enqueue under the same lock. Launch the reserved worker after unlock.

## 5. Regression witnesses

- [x] 5.1 Preserve existing `telemetry.forbidden-label` in `std/telemetry`: forbidden labels remain excluded. Preserve `std/telemetry/metrics_test.go`.
- [x] 5.2 Preserve `TestExportBoundsPrivacy` in `std/telemetry/export_bounds_privacy_test.go`, including content removal, redaction before serialization and forbidden identity dimensions. Preserve `TestExportRedactionFailsClosed` in `std/telemetry/export_test.go`. Add a spool admission regression that checks stored output and diagnostics for redaction, forbidden dimensions and redaction failure. Preserve `std/telemetry/export_acceptance_test.go`, `std/telemetry/spool_acceptance_test.go`, `std/telemetry/spool_recovery_test.go` and `std/telemetry/spool_crash_test.go` for delivery, recovery and durability.
- [x] 5.3 Preserve `TestFlowRecipes/unknown-profile-refused-before-call` in `std/flow/extract_test.go`. The recipe returns the error at `Invoke` and makes zero model calls. Preserve `std/flow/composition_scenarios_test.go` and the full-queue witness in `std/evals/online_acceptance_test.go`. Add ordinary regressions for cancellation and concurrent close.
- [ ] 5.4 Run targeted tests and affected race checks. Keep all existing scenario bindings.
