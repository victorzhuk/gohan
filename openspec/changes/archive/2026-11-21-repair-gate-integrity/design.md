# Design

## Shape of the change

Repair acceptance is independent of publication. Pending adapters remain visibly unverified until a separate release action verifies their published dependency and conformance. No tag is created by this change.

## Decisions

1. **Pending is not release readiness.** Mark `cel`, `lispico`, `langfuse`, and `agui` pending with the missing dependency reason. Keep `httpapi` pending. Do not promote any adapter merely because a local tag exists. A separate release action must establish that a published root version contains the required APIs. It must update pins and sums and verify each adapter using an isolated candidate with its pending status removed. Only then may that candidate land. An inventory sweep must distinguish eligible passes from pending and blocked skips.

2. **Explicit verification is fail-closed.** A named pending or blocked module returns a nonzero incomplete result, including mixed eligible and ineligible requests. `-list` remains a successful inventory operation. The default sweep may retain its inventory exit convention but must label skipped modules and the overall result incomplete, not release-ready.

3. **Tags are not publication evidence.** Fetch tags in the CI release job to make its view explicit. Test absent and present tags without allowing either to promote an adapter. If status determination still invokes Git, report a Git failure instead of treating it as readiness evidence.

4. **The types-index test asserts both boundaries.** Assert the shipped-only `not declared` row and verify the illustrative declaration does not produce a declared match or drift. Retain the handle exclusion test.

5. **Requirement provenance is checked against the owning capability.** Use each registry entry's `capability`, not its ID prefix. Require exactly one matching scenario block in that capability's main spec, or an explicit reviewed exception with a reason. Derive the overview ledger from the same exception data and reject stale exceptions. An exception never waives a passing subtest.

6. **Bindings retain their distinct evidence.** Identify a binding by package and full test path, not only its final segment or package. Deduplicate repeated events for one binding. Report all passing bindings. Any approved multiple-binding entry must enumerate exact owners and explain why each remains. Unexpected owners fail. Preserve every existing assertion and every backend conformance invocation.

The duplicate flow bindings in `core` and `core/stores` exercise different boundaries. The PostgreSQL workspace tests exercise a separate backend. The shared sandbox suite runs through multiple implementations. Do not rename or delete these witnesses merely to obtain a count of one. Inspect their scenario contracts and record legitimate owners explicitly. A fake or example pass is not evidence that a Docker or E2B implementation passed.

7. **Lane attribution cannot fabricate execution.** The current parser discards `Package` on passing events. Retain package and full test path with terminal pass events. `task spec:coverage` uses short tests without `full`, while `task spec:gate` uses `-short -tags full` for PostgreSQL and Redis. A build tag alone does not prove container execution, and `-short` can skip a test. Use an explicit, verified binding inventory for lane candidates, including shared suites invoked by tagged tests. Label a candidate unexecuted unless its own terminal pass appears in the current stream. Missing in-scope evidence still fails the gate.

8. **Race inventory matches the short test inventory.** Add the Redis leg and compare task leg lists, not a file-wide `grep -c`. Require a positive Redis test result.

9. **Preserve performance coverage.** `ci.yml` runs `task bench` and `task bench:gate` against PR base and head. `performance.yml` uses merge-base, latency and a separate load gate. Consolidation must retain the benchmark smoke, regression and load checks, their inputs and latency coverage, and bounded execution. Check branch protection requirements before removing a named CI status. If that status cannot change, retain it.

10. **API comparison respects handle identity.** Match handles by package-qualified identity, not bare names. Permit only additions to the completed method sets of the actual `Conversation` and generic `Flow` handles. Compare retained method signatures and imported type identities. Removals, changed signatures, renamed identities and all port method-set changes remain incompatible. Keep pre-v1 reporting and `-dump-ports` behavior unchanged.

## Risks and mitigations

- Pending status suppresses actual isolated verification. Reports must name every skipped module and never present the sweep as full release readiness.
- Duplicate approval names exact package and test paths. Additional or absent owners require review rather than a package-wide waiver.
- A lane candidate is not a pass. The current stream remains the only acceptance evidence.

## Verification

Repair closure requires `task lint`, `task spec`, `task test`, `task tools:test`, targeted verifier and API-check tests, the Redis race lane, and workflow checks. Run full container lanes when admitted. Record unavailable prerequisites as incomplete, not passing. Test absent and present tag cases without publishing. Verify every named adapter remains unverified until its separate release action.
