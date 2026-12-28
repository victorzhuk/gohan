# Design

## Context

The repository's verification floor relies on Go and Python tools under `tools/`, `Taskfile.yml`, and four GitHub Actions workflows. Inspection at `4356bc5` found concrete false-green and operational defects across those gates: `apicheck` ignores variadicity, type-parameter constraints, and build tags; `live_engines.py` truncates `$GITHUB_ENV`; `spec_coverage.py` silently skips ID-less scenarios, cross-spec duplicates, and stale binding entries; `gen_types_index.py` emits bogus `func` rows and skips signature checks unless headings carry one exact phrase; `adapterverify` has a dead `// indirect` parser branch and a 10m ceiling below PostgreSQL's runtime; `performance_gate.go` leaks worktrees and hashes ephemeral `RUNNER_NAME`; and `examples` `-tags full` Postgres S2 suites never execute in CI.

No runtime or port contract changes, so `.openspec.yaml` sets `skip_specs: true` and no ADR is reserved.

## Decisions

- Keep every gate tool stdlib-only (matching the repository rule that `tools/` imports no project package).
- In `tools/apicheck`, encode `sig.Variadic()`, type-parameter counts, and canonical constraint strings directly in `signatureIdentity` and `signatureString`, and compare generic named-type parameter constraints. Filter non-test files with `go/build.Context.MatchFile` using default build tags so tag-exclusive files do not collide.
- In `tools/live_engines.py`, open existing env files in append mode (`"a"`) rather than `"w"` so earlier `$GITHUB_ENV` entries survive. Keep image pinning consistent with Kafka and Zeebe by pinning `temporalio/temporal:1.10.1` by `@sha256:` digest.
- In `tools/spec_coverage.py`, fail `scan_specs` on any `#### Scenario:` block without an `ID:` line, fail `check_provenance` when a scenario ID appears in more than one spec file (`len(blocks) > 1`), fail `check_bindings` on keys absent from `scenarios.json` or entries with fewer than two owners, and fail when a scenario carrying `deferred_to` for a completed milestone emits passing results. Coordinate landing the `scan_specs` ID-less check with `reconcile-normative-contracts` so the existing 8 ID-less blocks in `runtime/spec.md` and `streams/spec.md` do not block unrelated PRs (land the spec cleanup first or in the same integration commit).
- In `tools/gen_types_index.py`, tighten the `func` regexes to ignore unexported methods and package-qualified pseudo-signatures, parse grouped Go parameter declarations (`a, b T`) without losing `a`'s type, fix `Emit||Invoke`, and enforce port method signature matching on every non-illustrative declared port regardless of heading wording.
- In `tools/adapterverify`, inspect comment tokens after `//` for `indirect` inside `requireLine`, allow a per-module timeout map (`30m` for `postgres` and `redis`, `10m` default), size the aggregate deadline for all selected lanes plus setup, and add `TestMigrations` and `TestRetention` to `requiredConformance["postgres"]` in coordination with `repair-storage-and-postgres-qualification` so `postgres` flips eligible only when those witnesses pass.
- In `tools/performance_gate.go`, remove only the worktree created by this invocation after checking its identity, parse `ns/op`, `B/op`, and `allocs/op` token-wise with optional `-<procs>` suffix, and replace `RUNNER_NAME` with stable host identity (`GOOS`, `GOARCH`, CPU model, CPU count).
- In `tools/release/main.go`, verify candidate baseline tags are annotated (or present on the configured remote) before accepting them, and preserve developer tags.
- For root `go.mod`, remove `toolchain go1.27.5` (keeping `go 1.27.4` aligned with `go.work`, all 17 adapters, `examples/go.mod`, and `docs/design/go-baseline.md`). Update `examples/go.mod` nominal pins to match current versions while keeping local `replace` directives for workspace development.
- Coordinate shared files: `tools/spec_coverage.py` and `openspec/scenarios.json` edits serialize with `reconcile-normative-contracts`.

## Verification

Run `timeout 2m python3 -B -m unittest discover -s tools -p '*_test.py'`, `timeout 2m go test -timeout 2m -p 2 -parallel 2 ./tools/...`, `task lint`, `task spec:types`, and `task spec:ledger`. Verify `tools/apicheck` semantic fixtures reject variadic-to-slice, constraint tightening, and build-tagged changes. Verify `tools/performance_gate.go` restores the initial worktree inventory. Verify tag selection leaves local refs unchanged.
