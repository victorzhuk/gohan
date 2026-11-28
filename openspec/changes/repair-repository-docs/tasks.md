# Tasks

## 1. Contracts and decisions

- [x] 1.1 Add the changelog entry under [Unreleased].

## 2. Entry documents

- [x] 2.1 Link the executable quickstart, correct the Go baseline and history write counts, and complete the selective package map with public graph helpers. Verify packets 33 and 34's integrated architecture edits.
  - Packets 33 and 34 verified in `docs/design/architecture.md`: the lease-probe and resume sentences in §4.2c, the budget rule with the ADR-0220 tables in §4.2a and the depguard sentence. No repeated edit.

## 3. Release documents

- [x] 3.1 Separate dated ADR-0173 evidence, verifier status, manifest pins and verifier-required identities. Compare HTTP API's manifest and expected root pin without claiming a release. Update adk-go and fallback documentation.
  - Release facts refreshed from `task adapters:verify -- -list`, the seventeen `adapter/*/go.mod` files, `expectedRoots`, the tags on origin and the module proxy. No difference from the planning-time facts.

## 4. Glossary and commands

- [x] 4.1 Point to the Taskfile inventory and fix the lane counts and full-test scope. Document exact scenario names and approved multi-owner bindings in `CONTEXT.md`.

## 5. Tracked files

- [x] 5.1 Remove `yield` and the obsolete monolith copy. Repair broken live links. Verify packet 32's resume-validation removal and retain its test and valid historical references.
  - `core/resume_validation.go` is absent and `core/resume_validation_test.go` (`TestResumeValidation`) is retained. `yield` and `docs/gohan-spec.md` are removed; `docs/archive/gohan-spec-v0.13.md` stays.

## 6. Closure

- [x] 6.1 Run targeted documentation and link checks. Verify packet 35's gate and Taskfile changes. Preserve existing scenario bindings.
  - Link check: 45 relative links, one unresolved by decision (`docs/adr/0213-postgres-session-history-row-transition.md:82`, ADR-0133 link). Archived change paths resolve except `openspec/specs/taint/spec.md:85`. `task tools:test` passed (97 tests). `openspec/scenario_bindings.json` is unchanged.
- [x] 6.2 Run required gates. Keep this row open until all pass.
  - `task lint` passed with zero lint issues and zero core budget violations. Limits: `timeout 1800s`, `GOMAXPROCS=2`, `GOFLAGS=-p=2`.
  - `task spec` passed types, provenance and the M4 gate with live Kafka, Temporal and Zeebe. All 939 scenarios were covered, with zero failed legs. Limits: `timeout 2400s`, legs at `-p 2`, `-parallel=2`, `GOMAXPROCS=2`, per-leg `-timeout` from `tools/spec_legs.py`.
  - `task test` passed across the workspace. Limits: `timeout 1800s`, `-p=2 -parallel=2`, `GOMAXPROCS=2`, per-leg `-timeout` from `Taskfile.yml`.
