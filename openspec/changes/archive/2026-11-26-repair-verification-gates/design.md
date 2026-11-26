# Design

## Gate defaults

Set `GATE` default to `M4` in `Taskfile.yml` and update `AGENTS.md`. Preserve registry milestones, deferral reasons, gate matching rules, and the raw `task spec:gate` command. ADR-0202 and ADR-0204 retain the three live rows at M3. ADR-0204 also names `subflows.child-events` in the outstanding floor. Full closure requires all four existing IDs to pass: `performance.live-kafka-refunds-under-load`, `performance.live-temporal-travel-under-load`, `performance.live-camunda-invoice-under-load`, and `subflows.child-events`. The live tests must use provisioned engines, record their versions, and run the required exactly-once cases under load. The child scenario must exercise a native nested run and prove matching live and replayed attribution without exposing child-local content or terminal events. Neither an offline pass nor a successful all-legs producer harness replaces the provisioned M4 verdict. Report that verdict separately and keep closure open on any nonzero result.

## Taskfile

One repo-owned producer serves both `spec:coverage` and `spec:gate`. Do not invoke a declared internal task as a public CLI subprocess. Emit only Go JSON on stdout and diagnostics on stderr. Preserve the exact failed leg name and nonzero pipeline status even when the consumer exits zero. Preserve `spec:coverage` arguments after `--` and the `spec:gate` `GATE` override. Test both public caller paths with distinguishable arguments.

Freeze these nineteen legs: root (`.`), `adapter/otel`, `adapter/mcp`, `adapter/openfeature`, `adapter/openai`, `adapter/anthropic`, `adapter/eino`, `adapter/httpapi`, `adapter/adkgo`, `adapter/docker`, `adapter/e2b`, `adapter/jev`, `adapter/cel`, `adapter/lispico`, `adapter/langfuse`, `adapter/agui`, `adapter/postgres`, `adapter/redis`, and `examples`. Both modes use `go test -json -short -p 2`. HTTP API and Docker use `-timeout 10m` in both modes. PostgreSQL and Redis use `-timeout 2m` for coverage and `-timeout 10m -tags full` for gate. All other legs use `-timeout 2m`. A skipped tagged scenario is not a pass. Use a working container runtime for full-tag gate evidence.

In `tools/workflows_test.py`, assert names, flags, deadlines and worker cap in both modes. Exercise the pipeline with all legs successful and with a named failed or missing leg whose consumer exits zero. Update the adapter verifier description to say eligible modules are checked and an incomplete sweep is reported.

## Doubles and CI

Share only equivalent HTTP API and AG-UI doubles. Preserve fixture-specific cancellation and replay controls. Hand changed fixtures to packet 28.

Preserve the required `performance / gate` status and the `ci / bench` job identity. `ci / bench` compares pull request base and head SHAs through `task bench:gate`. Its benchmark and load commands do not receive `--latency`. `performance / gate` uses the merge-base output and `github.sha` for its benchmark comparison. Its benchmark and load commands each receive `--latency`. Preserve these inputs and per-command strictness when removing duplication.

Both jobs currently use `ubuntu-latest`. The project designates the `performance / gate` runner class as the reference, not a fixed machine. Preserve strict latency and load evidence on that reference class. Do not describe advisory local or shared-runner results as strict evidence. Do not forward a blanket `--latency` to both commands. Test job identities, base/head inputs, command locations and each command's flags in `tools/workflows_test.py`.

Plan CPython 3.12 as the project tooling minor. The [Ubuntu 24.04 LTS release notes](https://documentation.ubuntu.com/release-notes/24.04/#toolchain-upgrades) state that Python defaults to 3.12. This selects a stable platform baseline, not evidence that project tooling passes. At apply, record the supported minor and its basis in `docs/design/testing.md`. Install CPython 3.12 before Python use in `ci.spec` and any performance job that gains Python use.

The unchanged Python suite ran 72 tests on CPython 3.12.11, with one failing M0 positive fixture at `tools/spec_coverage_test.py:167`. This is not green support evidence. At apply, resolve the fixture failure without weakening the gate contract and require the tooling suite to pass on CPython 3.12. Record that result separately from the raw M4 gate.

## Native child events

Forward the existing `LimitWarning` for `MaxCost` with child attribution. A child with no warning emits no record on the parent partition. Unlike a new lifecycle event, this does not widen the public event union or require new wire mappings. Other child payloads stay local, including tool arguments and results, guard details, suspension tokens, and terminal events. Typed output still crosses the tool-result guard.

An eligible synchronous native child uses the run and session assigned by the call boundary. Adoption requires a private, single-use capability scoped to that call, stack, session, and principal. Ambient identity alone cannot authorize adoption. The run has one lease owner. Preserve fenced writes, terminal outcomes, pending signals, and checkpoint/resume behavior. Only a successfully recorded child warning reaches the parent relay. Parent subscribers see the identical event and attribution on live attach and replay.

## Assertions

For `SnapshotFlags`, assert that the untyped unsupported-default error identifies key `bad` and type `float64`. Do not add a public typed error. Preserve `errors.Is` coverage for wrapped provider errors.

## Verification

Run bounded targeted workflow and flags tests, then the coverage and M4 gate at application time. Run the Python tooling suite on CPython 3.12 and record its result separately. Use `GOFLAGS=-p=2` and an outer deadline where wrappers lack a worker option. Record the all-legs harness verdict, raw M4 status and four outstanding IDs separately. Do not mark a skipped tagged case as passed. Keep gate-dependent closure open on failure.
