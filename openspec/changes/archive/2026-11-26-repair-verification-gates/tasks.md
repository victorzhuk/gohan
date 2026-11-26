# Tasks

## 1. Contracts and decisions

- [x] 1.1 Add the changelog entry under [Unreleased].

## 2. Gate defaults

- [x] 2.1 Set the default gate to `M4` and correct `AGENTS.md`. Preserve all four registry milestones and reasons. Record the four outstanding IDs as an integration blocker. Report the raw M4 result separately from the all-legs harness verdict.

## 3. Taskfile

- [x] 3.1 Implement the shared repo-owned producer and the exact nineteen-leg matrix in the design. Preserve stdout JSON, stderr diagnostics, exact leg identity and nonzero failure propagation.
- [x] 3.2 In `tools/workflows_test.py`, verify module names, both modes, flags, deadlines and worker cap. Exercise successful legs and a named failed or missing leg with a successful consumer. Verify `spec:coverage` argument passthrough after `--` and the `spec:gate` `GATE` override.
- [x] 3.3 Correct the adapter verifier description to distinguish eligible modules from an incomplete sweep.

## 4. Doubles and CI

- [x] 4.1 Share only equivalent transport doubles. Preserve cancellation and replay controls. Hand changed fixtures to packet 28.
  - Fixture baseline for packet 28 (`repair-runtime-adapter-fidelity`), per the serial handoff in `openspec/changes/IMPLEMENTATION_ORDER.md`: `adapter/agui/fixture_test.go`, `adapter/agui/scenarios_live_test.go`, `adapter/agui/restart_replay_test.go`, `adapter/agui/transport_parity_test.go`, and `adapter/httpapi/health_test.go`. No subtest name changed. The focused `TestScenariosLive`, `TestRestartReplay`, `TestTransportParity`, and `TestHealth` checks passed.
- [x] 4.2 Preserve `ci / bench` and required `performance / gate`, their respective base/head inputs, reference runner class, and per-command latency and load strictness. Test job identities, command locations, inputs and flags.
- [x] 4.3 Declare CPython 3.12 tooling support and the Ubuntu 24.04 LTS release-notes basis in `docs/design/testing.md`. Install it before Python use in `ci.spec` and any performance job that gains Python use.
- [x] 4.4 Resolve the M0 positive fixture failure at `tools/spec_coverage_test.py:167` without weakening gate behavior. Require a passing Python tooling suite on CPython 3.12. Record this evidence separately from the raw M4 gate.
  - Gate-mode fixtures read repository approvals through the default `--bindings` path. `run_script` now passes an empty approval file unless the test supplies its own.
  - V1: CPython 3.12.11, `Ran 82 tests`, `OK`, exit 0, no skips.

## 5. Assertions

- [x] 5.1 Assert that the unsupported `SnapshotFlags` error names `bad` and `float64`. Preserve `errors.Is` checks for wrapped provider errors.

## 6. Closure

- [x] 6.1 Run the targeted checks in the design. Preserve existing scenario bindings and distinguish skipped tagged scenarios from passes.
  - V1: `timeout 2m python3.12 -B -m unittest discover -s tools -p '*_test.py'` exited 0. CPython 3.12.11 ran 82 tests, no skips.
  - V2: `timeout 2m task tools:test` exited 0. Default Python ran 82 tests, no skips.
  - V3: `go test -short -p 2 -timeout 2m ./core -run 'TestFlagsPort$' -v` exited 0. Three subtests passed.
  - V4: `go -C adapter/httpapi test -short -p 2 -timeout 10m ./...` exited 0. `go -C adapter/agui test -short -p 2 -timeout 10m ./...` exited 1 on `TestWebSocketCloseJoinsSpawn`, then 0 on retry. It does not call the changed fixtures. The client close and the server cancellation assertion can race. The retry does not clear the flaky full-module check.
  - V5: `gofmt -l core adapter/agui adapter/httpapi` exited 0 with no output. The changed `t.Run` line search exited 1 with no matches.
  - V6: `GOFLAGS=-p=2 GOMAXPROCS=2 timeout 20m task lint` exited 0.
  - V7: `task spec:types`, `git diff --exit-code docs/design/types.md`, and `task spec:ledger` exited 0.
  - V8: First `GOFLAGS=-p=2 timeout 45m task spec:coverage` exited 201 in `adapter/agui`. The retained output did not name the failing test. The final-source run exited 0: `summary registered=898 subtests=3749 covered=845 missing=53 missing_in_scope=0 unregistered=0 failed_legs=0`. The coverage producer did not run the full-tag store scenarios. No missing or skipped scenario counts as a pass.
  - The WebSocket test now waits for the server handler to return before checking cancellation. The focused WebSocket race check and the full short AG-UI module check both exited 0 on the first post-fix run.
  - Both Python tooling commands still pass after the live-engine workflow changes: 82 tests each, no skips.
  - V10 (final tree): `timeout 2m python3.12 -B -m unittest discover -s tools -p '*_test.py'` exited 0. CPython 3.12.11 ran 93 tests, no skips.
  - V11 (final tree): `timeout 2m task tools:test` exited 0. Default Python ran 93 tests, no skips.
  - V12 (final tree): `go test -short -p 2 -timeout 150s ./core/...` exited 0 across eight packages. The short race run of the subflow and child-run tests exited 0 with no data race.
  - V13 (final tree): `GOFLAGS=-p=2 GOMAXPROCS=2 timeout 20m task lint` exited 0 after the terminal fallback repair. All three golangci-lint legs reported `0 issues.`
  - V14 (final tree): `gofmt -l` on core, `adapter/agui`, `adapter/httpapi` and the three live-test packages printed nothing. `go vet -p 2 ./core/...` exited 0.
  - V15: `task spec:types`, `git diff --exit-code docs/design/types.md` and `task spec:ledger` exited 0 before the review fixes. Those fixes did not change a public type, the tooling, or the registry.
  - V16 (final tree, engines provisioned): `GOFLAGS=-p=2 timeout 45m task spec:coverage` exited 0: `summary registered=898 subtests=3764 covered=849 missing=49 missing_in_scope=0 unregistered=0 failed_legs=0`. None of the four outstanding IDs is missing. The short coverage lane does not run the 49 full-tag store scenarios.
- [x] 6.2 Record the provisioned raw M4 gate result separately from the successful all-legs harness and Python tooling results. Keep this row open if the required gate is nonzero.
  - V9: `GOFLAGS=-p=2 timeout 60m task spec:gate` exited 201. Task reported the gate command's exit status 1. All nineteen legs completed. Exact output:

    ```text
    missing  performance.live-camunda-invoice-under-load  (performance, deferred_to M3)
    missing  performance.live-kafka-refunds-under-load  (performance, deferred_to M3)
    missing  performance.live-temporal-travel-under-load  (performance, deferred_to M3)
    missing  subflows.child-events  (subflows, deferred_to M3)
    summary registered=898 subtests=3882 covered=894 missing=4 missing_in_scope=4 unregistered=0 failed_legs=0
    ```

  - V1 harness: both nineteen-leg matrices passed. The producer failed the pipeline for a named failed or missing leg even with a zero consumer status.
  - V1 interpreter: CPython 3.12.11, `Ran 82 tests`, `OK`, exit 0, no skips.
  - V10 (final tree, provisioned): `task live:engines` provisioned Kafka 4.4.0, Temporal 1.10.1 and Zeebe 8.8.48. `GOFLAGS=-p=2 timeout 58m task spec:gate` exited 0: `summary registered=898 subtests=3897 covered=898 missing=0 missing_in_scope=0 unregistered=0 failed_legs=0`. No `missing`, `binding_*`, `unexecuted_full` or `failed_leg` diagnostic. The three live-engine witnesses and `subflows.child-events` pass. `task live:engines:down` removed all three containers.

## 7. Existing M4 witnesses

- [x] 7.1 Adopt the call-boundary run for an eligible synchronous native child and verify live and replayed event attribution, isolation, and lease ownership.
  - Red check: `timeout 150 go test -short -p 2 -timeout 2m ./core -run 'TestSubflowsIsolation$' -v` fails at the child run-adoption assertion. The other subtests pass.
  - Green check: `timeout 150 go test -short -p 2 -timeout 2m ./core -run 'TestSubflowsIsolation$' -v` exited 0. All seven subtests passed, including `subflows.child-events`.
  - Race check: `timeout 280 go test -short -race -p 2 -timeout 240s ./core -run 'TestSubflowsIsolation$|TestChildRun|TestBorrowedRuns|TestAdoptedChildRun|TestLifecycleRuns|TestSubflowHeartbeat|TestChildRelayable|TestSubflow'` exited 0 with no data race.
  - Review: quality, security and QA returned nine distinct findings. Locations below refer to the reviewed tree.
    - Medium, `core/child_run.go:273` and `core/flow_tool.go:286`: fixed. The borrowed terminal write and boundary fallback no longer overlap.
    - Medium, `core/conversation.go:426`: fixed. Adoption checks the minting principal's scope set against an independent snapshot.
    - Medium, `core/subflows_isolation_scenarios_test.go:810`: fixed. The scenario requires the same warning once on the child partition.
    - Low, `core/child_run.go:159`: accepted. Close refuses new relays without waiting on a sink delivery already in flight.
    - Low, `core/child_run.go:209`: accepted. Uncomparable store values cannot prove identity and refuse adoption.
    - Low, `core/flow_tool.go:265`: accepted. The boundary row names the flow that actually runs.
    - Low, `core/conversation.go:438`: fixed. The comment distinguishes adopted runs from fresh roots.
    - Low, `core/subflows_isolation_scenarios_test.go:570`: accepted. The delivery-timed assertion is supplementary. The sequence check establishes the relay's order within the parent tool call.
    - Low, `core/subflows_isolation_scenarios_test.go:843`: addressed at the relay boundary. The capability test checks that token-bearing suspension and terminal payloads cannot cross.
  - Review limits: no live suspension-token fixture, no warning generated from real model spend in the adoption scenario, and no intentionally overlapping borrowed terminal write fixture. Child-partition attach authorization and other consumers of the persisted flow name were outside the review scope.
  - Spec alignment: the main spec's normative Events rule now matches ADR-0221. OpenSpec replaces the Propagation requirement but does not merge Contract prose, so the Events rule is aligned separately. No wire fields or scenario IDs change.
- [x] 7.2 Provision Kafka, Temporal, and Zeebe; verify exact named gohan exactly-once scenarios under background load and record engine versions.
  - Kafka 4.4.0 passed redelivery and crash-after-consume recovery under load. The same run failed the Temporal 1.10.1 retry and duplicate-worker assertions. Zeebe 8.8.48 rejected the topology request as unauthenticated. All three disposable containers were removed.
  - Zeebe 8.8.48 then passed redelivery and concurrent duplicate-worker refusal under load with its local-development API settings. The targeted witness exited 0 and all three disposable containers were removed.
  - Temporal 1.10.1 passed activity redelivery and concurrent duplicate-worker refusal under load. Separate workflow IDs shared one operation ID. The loser returned a nonretryable `OperationExists` naming the recorded run. The targeted witness exited 0 and all three disposable containers were removed.
  - Final-tree witness run passed all three performance subtests and all six nested engine subtests without skips: Kafka 8.792s, Temporal 2.912s and Zeebe 2.027s.
