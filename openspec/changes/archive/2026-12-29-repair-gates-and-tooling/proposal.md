# Proposal

## Why

Several verification gates, CI jobs, and release checks at baseline `4356bc5` can pass falsely, lose environment state, leak worktrees, or fail to exercise shipped modules. Hardening the gates first ensures later Grill 5 repair changes are measured against accurate coverage, API compatibility, lint, and release checks.

Findings owned here: `arch5-17`, `spec5-2`, `spec5-3`, `spec5-4` (tooling side), `spec5-5`, `spec5-9`, `spec5-11` (stale M3 tags), `spec5-12` (tooling side), `spec5-13`, `spec5-14`, `spec5-15`, `spec5-16`, `spec5-17` (root/examples manifest side), `spec5-20`, `spec5-22` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

## What Changes

- Harden `tools/apicheck`: compare `sig.Variadic()`, type-parameter counts/constraints, and `//go:build` constraints; derive checked adapters in `adapter_requirements_test.go` from `go.work` (all 17 adapters instead of 7).
- Fix `tools/live_engines.py`: append to `$GITHUB_ENV` instead of truncating it, and pin `temporalio/temporal:1.10.1` by `@sha256:` digest.
- Harden `tools/spec_coverage.py`: fail on ID-less `#### Scenario:` blocks, cross-spec duplicate IDs, unknown keys or single-entry rows in `openspec/scenario_bindings.json`, and stale `deferred_to` tags on passing scenarios; prune the 31 single-entry binding rows and clear stale `"deferred_to": "M3"` from the three `performance.live-*` entries in `openspec/scenarios.json`.
- Fix `tools/gen_types_index.py`: filter unexported/qualified `func` regex false matches, check port method signatures without requiring `MUST be owned by` heading text, fix grouped-parameter parsing and the `Emit||Invoke` typo, and sync `tools/package_map.json`.
- Fix `tools/adapterverify`: parse `// indirect` after `//` in `requireLine`, support per-module conformance timeouts (`30m` for `postgres`/`redis`), and add `TestMigrations` and `TestRetention` to `requiredConformance["postgres"]` once qualified.
- Fix `tools/performance_gate.go`: remove only temporary worktrees created by this invocation, make `-<procs>` optional and parse metrics token-wise, hash stable OS/arch/CPU identity instead of ephemeral `RUNNER_NAME`, and add unit tests.
- Check `examples/testinfra` in `tools/examplelint/main.go`.
- Prevent unpublished local lightweight tags (such as `adapter/postgres/v0.1.0`) from becoming API baselines in `tools/release/main.go`, and test tag selection in a disposable repository.
- Align CI workflows and `Taskfile.yml`: compare merge-base vs `github.sha` in `ci.yml` perf gate, add job-level `timeout-minutes` to `live.yml`, gate Docker fixture pulls in `release.yml` on `adapter/docker`/root releases, run `examples` with `-tags full` in `test:full`, remove the redundant root `-tags full` leg, forward `{{.CLI_ARGS}}` in `lint:redis`, and run `examples` lint from `examples/`.
- Align root `go.mod` toolchain directive (`toolchain go1.27.5`) with `go-baseline.md` and the 18 sibling manifests, refresh stale `examples/go.mod` pins, and report local `core.test` and `scratchpad/` artifacts without deleting them.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. This change sets `skip_specs: true` because it modifies verification tools, CI workflows, manifests, and registry hygiene without changing any runtime or library capability contract.

## Impact

- Touches `tools/`, `.github/workflows/`, `Taskfile.yml`, `go.mod`, `examples/go.mod`, `openspec/scenario_bindings.json`, and `openspec/scenarios.json`.
- No exported Go API changes, no ADR required, no main capability spec edits.
- Must land before subsequent Grill 5 changes rely on `task spec`, `task api:check`, `task adapters:verify`, or `task bench:gate`.
