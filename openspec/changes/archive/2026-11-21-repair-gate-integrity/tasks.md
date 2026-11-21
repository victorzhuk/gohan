# Tasks

Repair closure does not require a root publication. Keep all checks open until their evidence is recorded.

## 1. Scaffolding

- [x] 1.1 Map each [tooling acceptance case](acceptance.md) to the verifier, coverage or API-check test that proves it. Do not register tooling cases as library scenario IDs.

## 2. Release verification

- [x] 2.1 Mark `cel`, `lispico`, `langfuse`, and `agui` pending with dependency reasons. Keep `httpapi` pending. Test absent and present tags and prove neither promotes a module. Report each skipped module and an incomplete overall sweep, without claiming release readiness.
- [x] 2.2 Return nonzero for every explicit pending or blocked `-mod` request, including mixed requests. Preserve `-list` as inventory. Extend verifier CLI tests for eligible, pending, blocked, mixed, and list cases.
- [x] 2.3 Fetch tags in `release-verify`. Reconcile the two PR performance workflows without losing `task bench`, base/head regression, merge-base latency, or load coverage. Bound each retained performance step. Preserve required CI status names unless their owner approves a change. Test workflow structure and triggers.
- [x] 2.4 Correct the illustrative-block fixture to assert the shipped-only `not declared` row. Assert the illustrative declaration cannot cause a match or drift. Preserve the handle exclusion test. Run `task tools:test`.

## 3. Scenario gate

- [x] 3.1 Check every registry ID against scenario blocks in its `capability` spec. Require a reviewed reason for each exception and reject stale exceptions. Generate the overview ledger from that data. Test wrong capability, duplicate blocks, missing blocks, and stale exceptions. Preserve subtest requirements.
- [x] 3.2 Record distinct terminal passes by package and full test path. Report each owner and binding count. Approve multiple owners only by exact binding identity and reason. Reject unexpected owners. Inspect existing flow, sandbox, shared-suite, and PostgreSQL bindings. Preserve all assertions and backend invocations. Test repeated events, same-package distinct paths, and unexpected owners.
- [x] 3.3 Attribute only observed passes to their actual package and test path. Inventory full-tag-only candidates, including tagged callers of shared suites. Report unexecuted candidates separately from passes and missing in-scope failures. Test short-mode skips, absent events, shared-suite calls, and actual passes. Correct the testing inventory and suite attribution in existing docs.
- [x] 3.4 Add `adapter/redis` to `test:race`. Compare its module legs with `task test`. Require an observed Redis test pass in the race lane.

## 4. API check handles

- [x] 4.1 Match the actual `Conversation` and generic `Flow` handles by package-qualified identity. Allow only additive completed methods. Test handle addition, removal, signature and imported-type changes, same-named non-handle interfaces, and port growth. Preserve pre-v1 reporting and byte-identical `-dump-ports`.

## 5. Close

- [ ] 5.1 Run `task lint`, `task spec`, `task test`, and `task tools:test`. Run targeted verifier, API-check, Redis race, and workflow checks. Run admitted full container lanes. Record skipped or unavailable prerequisites as incomplete. Document the verifier exit change in `CHANGELOG.md`.

  Evidence: `task tools:test` (72 tests) and `task api:check` pass; targeted verifier, API-check, workflow, and Redis race checks pass. `task spec` and `task test` are green on every non-container leg; the Docker daemon, PostgreSQL and Redis container prerequisites are unavailable in this environment, so `adapter/docker`, `adapter/postgres` and the container-backed `adapter/redis` leg report their prerequisites as incomplete instead of passing evidence. `golangci-lint` is absent from the environment, so `task lint` was not run. Both gaps are recorded, not waived.

## Release handoff (not a repair task)

After a suitable root version is published, the release owner verifies the required APIs, updates the five adapter pins and sums, and removes their pending statuses in the release candidate. Each adapter must pass isolated non-short conformance against its published dependency before release. This repair neither publishes the root nor declares these adapters ready.