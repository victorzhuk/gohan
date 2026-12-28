# Tasks

## 1. API compatibility and release baseline guards

- [x] 1.1 Update `tools/apicheck/main.go` (`methodSignature`, `parseUnits`, `signatureIdentity`, `tupleIdentity`, `signatureString`, `tupleString`) to include `sig.Variadic()`, type-parameter count and canonical constraint identities on functions and generic named types, and `go/build.Context.MatchFile` filtering. Add regression cases to `tools/apicheck/semantic_test.go` and verify with `timeout 2m go test -timeout 2m -p 2 -parallel 2 ./tools/apicheck/...`.
- [x] 1.2 Update `tools/apicheck/adapter_requirements_test.go` to derive the adapter module list dynamically from `go.work` so all 17 adapters are checked. Verify all 17 module names run with `timeout 2m go test -v -p 2 ./tools/apicheck/... -run TestAdapter`.
- [x] 1.3 Update `tools/release/main.go` to refuse unpushed local lightweight tags as API baselines (checking remote existence/tag type). Use a disposable repository to prove an unpublished lightweight tag cannot affect selection. Preserve local refs. Add unit tests and verify with `timeout 2m go test -timeout 2m -p 2 ./tools/release/...`.

## 2. Spec coverage and types index tooling

- [x] 2.1 Update `tools/spec_coverage.py` (`scan_specs`, `check_provenance`, `check_bindings`, deferred-milestone check) to fail on ID-less `#### Scenario:` blocks, cross-spec duplicate IDs (`len(blocks) > 1`), unknown keys or `< 2`-owner rows in `openspec/scenario_bindings.json`, and stale `deferred_to` tags on passing scenarios. Add unit tests in `tools/spec_coverage_test.py` (or existing `tools/*_test.py`). Prune the 31 single-entry rows from `openspec/scenario_bindings.json` and remove stale `"deferred_to": "M3"` from `performance.live-{kafka-refunds,temporal-travel,camunda-invoice}-under-load` in `openspec/scenarios.json`. Verify with `timeout 2m python3 -B -m unittest discover -s tools -p '*_test.py'` and `python3 tools/spec_coverage.py --check-provenance --check-overview --overview docs/overview.md` (coordinate with `reconcile-normative-contracts` for the 8 existing ID-less blocks).
- [x] 2.2 Update `tools/gen_types_index.py` to stop matching package-qualified pseudo-signatures and unexported receiver methods (removing bogus `exec`, `isEvent`, `notes`, `permission` rows from `docs/design/types.md`), enforce port method signature drift checks across all normative ports without requiring `MUST be owned by`, fix grouped parameter parsing in `declared_signature`, and fix the `Emit||Invoke` typo. Sync `tools/package_map.json` (drop phantom `"eino": "runtime"`, add `"lifecycle"` and `"routing"`). Add unit tests and verify with `timeout 2m python3 -B -m unittest discover -s tools -p '*_test.py'` and `python3 tools/gen_types_index.py`.

## 3. Adapter verifier, example lint, and performance gate

- [x] 3.1 Update `tools/adapterverify/main.go` so `requireLine` checks `indirect` in comment tokens after `//`, add per-module conformance timeouts (`30m` for `postgres` and `redis`, `10m` default), bound the aggregate deadline above the selected lanes plus setup time, and add `TestMigrations` and `TestRetention` to `requiredConformance["postgres"]` (coordinate status promotion with `repair-storage-and-postgres-qualification`). Add regression tests in `tools/adapterverify/main_test.go` and verify with `timeout 2m go test -timeout 2m -p 2 ./tools/adapterverify/...`.
- [x] 3.2 Update `tools/examplelint/main.go` to check `examples/testinfra` for forbidden imports (exempting only `main.go`/`README.md` layout checks). Add a regression test and verify with `timeout 2m go test -timeout 2m -p 2 ./tools/examplelint/...` and `go run ./tools/examplelint`.
- [x] 3.3 Update `tools/performance_gate.go` to remove only its own verified temporary worktree on success, error and cancellation, make `-<procs>` optional and parse `ns/op`/`B/op`/`allocs/op` token-wise, and hash stable OS/arch/CPU identity instead of `RUNNER_NAME`. Create `tools/performance_gate_test.go` covering parsing, identity stability, and worktree cleanup. Verify with `timeout 2m go test -timeout 2m -p 2 ./tools/...` and confirm the initial worktree inventory is unchanged.

## 4. Live engines, CI workflows, Taskfile, and workspace hygiene

- [x] 4.1 Update `tools/live_engines.py` so `write_env` appends (`"a"`) instead of truncating (`"w"`), and pin `temporalio/temporal:1.10.1` by `@sha256:` digest. Add a test proving prior env lines are preserved, and verify with `timeout 2m python3 -B -m unittest discover -s tools -p '*_test.py'`.
- [x] 4.2 Update `.github/workflows/ci.yml` to compare merge-base vs `github.sha` in the performance gate job (matching `performance.yml`); add job-level `timeout-minutes` to every job in `.github/workflows/live.yml`; gate `fetch-apk-cache.sh` and `docker pull alpine:3.23` in `.github/workflows/release.yml` on `adapter/docker` or root releases. Validate workflow syntax and test scripts locally.
- [x] 4.3 Update `Taskfile.yml` to add `go -C examples test -timeout 10m -tags full -p 2 ./...` to `test:full` (and build/lint `examples` with `-tags full` in CI), remove the redundant root `-tags full` leg, forward `{{.CLI_ARGS}}` in `lint:redis`, and run `examples` lint from `examples/`. Verify `task lint` and `task --list`.
- [x] 4.4 Remove `toolchain go1.27.5` from root `go.mod` so all 19 manifests match `go 1.27.4` (`docs/design/go-baseline.md`), refresh stale nominal pins in `examples/go.mod` (retaining workspace `replace` entries), and report local `core.test` and `scratchpad/` artifacts without deleting them. Verify with `go work sync` check (no drift) and `git status -sb`.

## 5. Integration check

- [x] 5.1 Run `timeout 2m python3 -B -m unittest discover -s tools -p '*_test.py'`, `timeout 2m go test -timeout 2m -p 2 -parallel 2 ./tools/...`, `task lint`, and `task spec:ledger`; record exact outputs and exit statuses.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
