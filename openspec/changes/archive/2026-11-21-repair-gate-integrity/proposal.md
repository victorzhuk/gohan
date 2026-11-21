# Proposal

## Why

Every gate reports a wrong answer in at least one mode, all verified against the tree at `54abbdb5`:

- `task adapters:verify` fails for four release-eligible modules. `adapter/cel` and `adapter/lispico` import `core/flowdef`, `adapter/langfuse` imports `std/skills`, and `adapter/agui` uses `types.EventMeta.ChildRunID`, `types.AssistantMessage.MessageID` and `gohan.MetaStream`; none of those exist in the root release each module pins (`v0.2.0`/`v0.3.0`). Isolated verification stops at `go mod tidy -diff` for each.
- An explicit request to verify a pending or blocked module prints `SKIP` and exits 0 (`adapterverify -mod adapter/httpapi`).
- CI's `release-verify` checkout does not fetch the tags used by the existing `httpapi` status decision.
- `task tools:test` fails on HEAD: `test_illustrative_block_excluded_from_port_table` forbids any `| \`Port\` |` row while the generator emits informational `not declared` rows for shipped-only interfaces. CI's `spec` job is red.
- The scenario gate cannot establish whether every registered ID has a requirement block, distinguish duplicate subtest bindings, or attribute a passing ID to a package. The overview ledger is hand-maintained. Shared sandbox bindings do not by themselves establish which implementation passed.
- `adapter/redis` is the only module missing from `task test:race`, which is the only test lane CI runs.
- Two PR benchmark gates disagree: `ci.yml` benches without `--latency` and wraps `loadgate` in a 15-minute timeout; `performance.yml` benches with `--latency` against the merge-base and has no timeout on its load step.
- `tools/apicheck` compares `Conversation` and `Flow` exactly like ports, so the handle growth `docs/design/compatibility.md` permits would fail `api:check` at the first v1 tag.

## What Changes

- `tools/adapterverify`: report the four affected adapters as pending until a separately verified published root supports them. Explicit requests for pending or blocked modules fail as incomplete. A default sweep reports its skipped modules and does not claim complete release readiness.
- `.github/workflows/ci.yml`: fetch tags for `release-verify`. Consolidate PR performance checks only after preserving both jobs' distinct coverage and required status obligations.
- `tools/gen_types_index_test.py`: assert the informational `not declared` row while retaining the illustrative-declaration exclusion check.
- `tools/spec_coverage.py`: validate registry-to-spec provenance, report distinct passing bindings with package attribution, and detect unapproved duplicate bindings. Report full-tag-only candidates separately without counting them as passing evidence.
- `Taskfile.yml`: add `adapter/redis` to `test:race`.
- `tools/apicheck`: permit additive methods only on the identified gohan handles. Preserve signature, removal, imported-type identity, and exact port checks.

## Capabilities

### New Capabilities

None. These are repository verification tools, not a new gohan capability. [Tooling acceptance](acceptance.md) defines their observable behavior.

### Modified Capabilities

None.

## Impact

Implementation may update the verifier, coverage and API tools and their tests, registry metadata, test bindings, workflows, task wrappers, and affected existing docs. No root release or adapter publication is part of this repair.

The exit status for an explicitly requested pending or blocked module changes from zero to nonzero. `-list` remains an inventory operation.
