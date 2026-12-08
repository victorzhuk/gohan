## 1. Chat span lifecycle

- [x] 1.1 End the chat span exactly once on every model-call exit path, including reserve failure, replay and reconciliation refusal. Prove `telemetry.chat-span-closes-on-error` in `core` with an end-callback counter per span; keep `telemetry.same-tree-on-all-backends` green.
- [x] 1.2 Prove `telemetry.chat-span-closes-on-every-outcome` across success, provider error, context cancellation and both context-overflow attempts; keep `telemetry.ttft-and-tpot` and `telemetry.loop-detection` green as carried regression witnesses.

## 2. Gauge forwarding

- [x] 2.1 Forward the gauge surface through the run-identity decorator when its immediately wrapped sink implements it, terminate forwarding at the innermost sink, apply the run identity after caller attributes and leave the unsupported-gauge diagnostic with the layer holding the diagnostics. Prove `telemetry.identity-wrapper-forwards-gauge`, `telemetry.gauge-forwarding-through-nested-wrappers` and `telemetry.gauge-dropped-without-support` in `core`; keep `telemetry.bulkhead-occupancy` and `telemetry.bulkhead-cancelled-wait` green.

## 3. Bounded shutdown

- [x] 3.1 Export settlement records under the shutdown context, stop waiting at the deadline for a noncooperating sink, and report unacknowledged records as unresolved rather than delivered or retried on a background context. Prove `release.online-shutdown-bounded` and `release.online-shutdown-closure-dispositions` in `std/evals`; keep `release.online-bounded` and `release.online-unscored` green.

## 4. Judge score parsing

- [x] 4.1 Parse the rubric's inclusive 0..1 score without reading list numbering, apply the labelled-then-last precedence for multiple in-scale numbers, keep a stated zero as a scored result and return an unscored `judge_failed` result when no score token exists, in both online judging and calibration. Prove `release.judge-score-ignores-list-numbering`, `release.judge-score-zero-is-valid` and `release.judge-score-missing-is-unscored` in `std/evals`; keep `release.judge-median` green.

## Landing corrections

- [x] Take the chat span cancellation exit from a cancelled run context. Prove the drive returns an error whose chain carries `context.Canceled` and ends its span once.
- [x] Hold an export until its attempt reaches the sink before it gives up on an ended context. Prove `CloseUnscored` leaves three unacknowledged records unresolved and `CloseSkipped` leaves one.

## 5. Sync

- [x] 5.1 Register the new scenario IDs in `openspec/scenarios.json` and run `task spec:types`.
- [x] 5.2 Run `task lint`, `task spec` and `task test` (`-short`); all gates green.