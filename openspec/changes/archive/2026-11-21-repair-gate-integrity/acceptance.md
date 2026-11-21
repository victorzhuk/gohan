# Repository tooling acceptance

These cases exercise repository commands. They are not library capability scenarios and do not enter `openspec/scenarios.json`.

### Requirement: Adapter verification distinguishes incomplete results

The adapter verifier SHALL report each pending or blocked module as unverified. An explicitly requested pending or blocked module SHALL cause a nonzero result. A local tag SHALL NOT by itself establish publication or promote an adapter to release-eligible status. The inventory listing SHALL remain available without verification.

#### Scenario: Explicit pending module
- WHEN an operator requests verification of a pending adapter
- THEN the verifier reports the adapter as unverified and exits nonzero

#### Scenario: Local tag exists
- WHEN the required root tag exists locally but publication and isolated adapter conformance have not been established
- THEN the adapter remains pending and the verifier does not report it as release-ready

#### Scenario: Inventory includes blocked modules
- WHEN the default sweep encounters a blocked adapter
- THEN it identifies the adapter and marks the overall verification incomplete

### Requirement: Scenario provenance is accountable

The scenario gate SHALL resolve each registry ID against scenario blocks in its registered capability spec. A missing block SHALL require a reviewed exception with a reason. An exception SHALL NOT substitute for a passing subtest. Stale exceptions and duplicate blocks SHALL fail the provenance check.

#### Scenario: ID belongs to another capability
- WHEN a registered ID has a scenario block only in a different capability spec and has no exception
- THEN the provenance check fails and identifies the ID

#### Scenario: Exception becomes stale
- WHEN an excepted ID gains its matching scenario block
- THEN the provenance check fails until the exception is removed

### Requirement: Scenario evidence identifies passing bindings

The scenario gate SHALL attribute terminal passes to their package and full test path. Repeated events for the same binding SHALL count once. Multiple bindings SHALL require an explicit approval naming each exact binding and its reason. An unapproved binding SHALL fail the gate. A skipped, failed, absent or unterminated binding SHALL NOT count as a pass.

#### Scenario: Two distinct bindings pass
- WHEN two different test paths pass the same registered ID without approval
- THEN the gate reports both paths and fails

#### Scenario: Shared suite is skipped
- WHEN a shared suite has a tagged caller but its scenario subtest emits no terminal pass
- THEN the gate does not count that caller as passing evidence

### Requirement: Lane reports do not imply execution

Coverage reports SHALL distinguish unexecuted full-tag lane candidates from observed passes. Candidate attribution SHALL include shared suites invoked by tagged callers. The milestone gate SHALL continue to fail for missing in-scope passing evidence.

#### Scenario: Full tag does not execute a scenario
- WHEN a full-tagged test is skipped in short mode
- THEN the report does not attribute a pass to that test and an in-scope missing scenario fails the gate

### Requirement: API compatibility recognizes gohan handles

The API checker SHALL allow additive completed methods on the package-qualified gohan `Conversation` and `Flow` handles. It SHALL reject removed or changed handle methods and changes to the completed method sets of ports at the strict compatibility threshold. It SHALL preserve imported type identity checks and pre-v1 reporting.

#### Scenario: Handle gains a method
- WHEN a strict comparison finds a new method on the gohan `Flow` handle and all previous methods are unchanged
- THEN the added method is compatible

#### Scenario: Port gains a method
- WHEN a strict comparison finds a new method on a port or a same-named unrelated interface
- THEN the comparison reports an incompatible change

#### Scenario: Handle signature changes
- WHEN a strict comparison finds an existing handle method with a changed imported parameter type
- THEN the comparison reports an incompatible change

## Tooling acceptance test map

| Requirement | Scenario | Proving test |
|---|---|---|
| Adapter verification distinguishes incomplete results | Explicit pending module | `tools/adapterverify`: `TestRunExplicitPendingModuleFails` |
| Adapter verification distinguishes incomplete results | Local tag exists | `tools/adapterverify`: `TestLocalTagNeverPromotes` |
| Adapter verification distinguishes incomplete results | Inventory includes blocked modules | `tools/adapterverify`: `TestRunListsPendingWithoutFailing`, `TestRunExplicitBlockedModuleFails`, `TestRunMixedExplicitRequestVerifiesEligibleAndFails` |
| Scenario provenance is accountable | ID belongs to another capability | `tools/spec_coverage_test.py`: `test_provenance_wrong_capability_fails` |
| Scenario provenance is accountable | Exception becomes stale | `tools/spec_coverage_test.py`: `test_provenance_stale_exception_when_block_lands`, `test_provenance_exception_absent_from_registry_is_stale` |
| Scenario provenance is accountable | (supporting: duplicate and missing blocks) | `tools/spec_coverage_test.py`: `test_provenance_duplicate_blocks_fail`, `test_provenance_missing_block_needs_exception`, `test_provenance_blocks_present_passes` |
| Scenario evidence identifies passing bindings | Two distinct bindings pass | `tools/spec_coverage_test.py`: `test_two_distinct_passing_bindings_need_approval`, `test_same_package_distinct_paths_need_exact_approval` |
| Scenario evidence identifies passing bindings | Shared suite is skipped | `tools/spec_coverage_test.py`: `test_skipped_subtest_does_not_cover`, `test_failed_subtest_does_not_cover`, `test_run_without_terminal_event_does_not_cover`, `test_repeated_pass_events_count_once` |
| Scenario evidence identifies passing bindings | (supporting: exact approvals) | `tools/spec_coverage_test.py`: `test_approved_exact_bindings_pass`, `test_approved_owner_absent_fails` |
| Lane reports do not imply execution | Full tag does not execute a scenario | `tools/spec_coverage_test.py`: `test_skip_only_full_lane_candidate_is_unexecuted_and_gate_fails`, `test_full_lane_pass_counts_as_evidence` |
| API compatibility recognizes gohan handles | Handle gains a method | `tools/apicheck`: `TestGohanHandleAdditiveGrowth` |
| API compatibility recognizes gohan handles | Port gains a method | `tools/apicheck`: `TestDiffTrees` |
| API compatibility recognizes gohan handles | Handle signature changes | `tools/apicheck`: `TestGohanHandleAdditiveGrowth`, `TestDiffTrees` |
