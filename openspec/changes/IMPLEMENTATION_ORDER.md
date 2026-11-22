# Implementation order

This order separates recorded API freeze from unfinished milestone acceptance. Existing uncommitted repair and research-report work retains its ownership.

| Order | Change | Completion dependency |
|---|---|---|
| 1 | repair-call-authority | Approved authority baseline |
| 2 | repair-token-recovery | Authority integrated |
| 3 | repair-provider-composition | Authority and recovery integrated |
| 4 | repair-sandbox-isolation | Preceding three repairs integrated |
| 5 | repair-network-pinning | Sandbox isolation integrated |
| 6 | repair-release-verification | All five repair outcomes integrated |
| 7 | telemetry-export-contracts | Release verification passes |
| 8 | telemetry-local-wal | Export contract accepted and implemented |
| 9 | production-online-evaluation | WAL and required release identity support available |
| 10 | m2-research-report-example, m2-data-analyst-example | Their composed public paths pass |
| 11 | m2 closure reconciliation | Example acceptance and milestone evidence complete |
| 12 | scoped m3, then remaining m4 | Predecessor acceptance reviewed |
| 13 | m4 wave 1: `m4-flow-recipes`, `m4-skills`, `m4-evals-import`, `m4-openfeature-flags`, `m4-jev-decider`, `m4-spec-types-portcheck` | Order 12 closed |
| 14 | m4 wave 2: `m4-langfuse-prompts`, `m4-agui-transport`, `m4-httpapi`, `m4-flowdef-core` | Wave 1 integrated |
| 15 | m4 wave 3: `m4-cel-expressions`, `m4-lispico-frontend`, `m4-example-processes` | Wave 2 integrated; a definition compiles before an expression language is admitted |
| 16 | m4 umbrella closure | Every child change integrated and the umbrella integration acceptance met |

repair-runtime-safety-contracts is the integration umbrella, not a seventh competing repair implementation. Serialize overlapping core/store/document edits.

m2-api-freeze records completed work and seven local v1.0.0 tags. Review it for archive eligibility without moving tags or claiming unfinished examples are complete. m2-e2b-sandbox is archived at `openspec/changes/archive/2026-11-16-m2-e2b-sandbox`: its credential-free half is implemented and green, and its 15 live rows stay unchecked with their exact unblock condition (an E2B credential, a sandbox domain and the O3 network fixture), so no authoring work is pending there.

production-online-evaluation owns only the minimum online slice pulled forward from M4. Full shadow orchestration and other release scope remain with their milestone owners. New package scenarios remain proposed until implementation admission registers them. No active coverage claim follows from authoring these packages.

Orders 13 to 16 are the M4 milestone split into three waves and a closure, matching `openspec/changes/m4/design.md`. Wave membership follows implementation dependencies, not authoring order: `m4-langfuse-prompts` waits on `m4-skills`, the three language changes wait on `m4-flowdef-core`, and the five catalog examples wait on the surfaces they exercise. The three `performance.live-*` legs stay with the M3 record and its blocked admission; `m4-example-processes` owns the scheduled workflow that would run them, not the assertions. ADR-0204 records the scope reconciliation and the exit floor.

`m4-jev-decider` is archived at `openspec/changes/archive/2026-11-17-m4-jev-decider`: the offline decider half is implemented and green, and its one live row stays unchecked with its exact unblock condition (official Jev API documentation and endpoint), so no authoring work is pending there.

The further completed changes archived on 2026-11-17 are `coverage-leg-failure-visibility`, `governance-fail-closed` (its nine added requirements synced into the main specs), `m2-api-freeze` (no tag moved), the four wave-1 children `m4-evals-import`, `m4-flow-recipes`, `m4-openfeature-flags` and `m4-skills`, `production-online-evaluation`, `records-map-integrity`, the six `repair-*` changes with `repair-release-verification`'s three runtime requirements synced, `scenario-record-reconciliation`, `telemetry-export-contracts` and `telemetry-local-wal`. Every archived change was complete; the remaining active changes are the M4 umbrella and the unstarted M4 children.

`m4-spec-types-portcheck` is archived at `openspec/changes/archive/2026-11-17-m4-spec-types-portcheck`: the port method-set check ships, the two declarations it found stale were synced with ADR-0205, and task 3.2 stays unchecked only for the two legs the apply environment cannot run (`task lint` needs `golangci-lint`; `task api:check` needs a writable Git directory for its comparison worktree), so no authoring work is pending there.

`m4-cel-expressions` is archived at `openspec/changes/archive/2026-11-19-m4-cel-expressions`: the CEL expression language ships with its three scenarios green, and `task lint`, `task spec`, `task test` and `task api:check` pass across the workspace, so no authoring work is pending there.

`m4-lispico-frontend` is archived at `openspec/changes/archive/2026-11-19-m4-lispico-frontend`: the Lisp definition front-end and the restricted expression language ship with `languages.same-definition-two-front-ends` green, `task lint`, `task spec`, `task test` and `task api:check` pass across the workspace, and the duplicate scenario block left in the definitions requirement is collapsed so the id lives in the Lispico requirement alone.

`m4-example-processes` is archived at `openspec/changes/archive/2026-11-19-m4-example-processes`: the five missing catalog examples ship under `examples/` with offline acceptance tests, README requirement maps, the `examples:run` extension and `.github/workflows/live.yml` on `schedule` and `workflow_dispatch` only. `task examples:test` and `task examples:run` pass across twelve examples, the race sweep over the five new packages is green, and `task spec`, `task test` and `task api:check` pass. The provider-live, three load, Jev, `pool/day`, same-transaction journaling and real MCP client legs stay unchecked with their exact unblock conditions; the `task lint` leg is unrun because `golangci-lint` is absent from the apply environment, so the change is archived with nine incomplete tasks. The M4 umbrella remains the only active change.

`m4` is archived at `openspec/changes/archive/2026-11-20-m4`: every child change had shipped and been archived, so the umbrella closed on integration acceptance alone. The scenario registry is reconciled against the gate run — 293 of the 297 rows carrying `deferred_to` lost it because each id's exact subtest passes — and the M4 gate floor is the admitted blocked set, `performance.live-camunda-invoice-under-load`, `performance.live-kafka-refunds-under-load`, `performance.live-temporal-travel-under-load` and `subflows.child-events`, all deferred to M3 with their recorded admissions. `task spec`, `task lint`, `task test` and `task api:check` exit 0 on the merged tree, and no active change remains.

## Post-M4 repair wave (2026-11-21)

Numbers identify packets, not nine serial releases. Start the gate repair first: its provenance checks are the shared verification baseline. Independent implementation may proceed while those checks are repaired. Only the handoffs below constrain integration.

| Order | Change | Integration handoff |
|---|---|---|
| 17 | `repair-gate-integrity` | None. Close on correct verification results, not a future root release. Pending adapters remain unverified. |
| 18 | `repair-native-run-limits` | None. Owns resolved per-flow limits and their preset wiring. |
| 19 | `repair-native-recovery` | Use 18's resolved limits in native recovery fixtures. Owns runtime selection, consumed decisions and settlement. |
| 20 | `repair-turn-loop-fidelity` | Use 18's driver limit semantics when migrating lifecycle tests. Owns durable retry progress. Prove replay with 19 before claiming crash parity. |
| 21 | `repair-model-call-supervision` | Integrate preset composition after 18. Provider supervision and preview work can start independently. |
| 22 | `repair-postgres-storage-bounds` | No product prerequisite. Separate expansion, bridge deployment, writer drain, reconciliation, cutover and later retirement. Never embed retirement in the expansion release. |
| 23 | `repair-boundary-admission` | No product prerequisite. Preserve snapshot cursors in 22's listing tests. This packet owns request admission, identity documentation and checkpoint error hygiene. |
| 24 | `repair-transport-fidelity` | No product prerequisite. Isolated adapter release readiness depends on published pins, not on the workspace test result. |
| 25 | `repair-published-surface` | Take adapter status from 17 before landing the inventory. Internal fixes and example lint fixtures need not wait for the other packets. |

For each library delta, land the approved ADR, main-spec sync, registry rows and exact test bindings together before the milestone gate. Do not add temporary provenance exceptions. Keep existing bindings and unchanged scenarios. Report a container-only witness as passed only when its named test emits a terminal pass in the required lane.

Serialize shared-file edits rather than blocking whole packets: 18 owns bounds in `Explain`, 20 owns retry-write accounting and 21 owns preview assembly. Coordinate 22 and 23 on Postgres session listing. Integrate registry rows, generated types and changelog entries one packet at a time against the current tree.

ADR reservations: 0207 run-limits, 0208 native-recovery, 0209 boundary admission, 0210 turn-loop. Boundary admission consumed 0209 before turn-loop integration. Assign available identifiers to model supervision, postgres storage and transport fidelity at integration. Orders 17 and 25 edit no spec text and add no ADR.

`repair-gate-integrity` is archived at `openspec/changes/archive/2026-11-21-repair-gate-integrity`. The adapter verifier marks `agui`, `cel`, `langfuse`, `lispico` and `httpapi` pending with the missing root surface, never promotes a module from a local tag, fails an explicit request for a pending or blocked module, and labels a default sweep incomplete. The scenario gate resolves every registry ID against its capability spec with nine reviewed exceptions, reports exact package and test-path bindings with 128 approved multi-owner entries, rejects stale exceptions and unapproved owners, reports unexecuted full-lane candidates separately, and derives the overview ledger. `task test:race` gained the Redis leg, `task api:check` permits additive gohan-handle methods, and both PR performance workflows keep their gates with bounded steps. `task tools:test`, `task api:check`, the targeted verifier, API-check, workflow and Redis race checks pass. `task spec` and `task test` are green on every non-container leg; the Docker daemon and the PostgreSQL and Redis container prerequisites are unavailable in this environment, so those legs stay incomplete, and `task lint` was not run because `golangci-lint` is absent. Both gaps are recorded rather than waived.

`repair-native-run-limits` is archived at `openspec/changes/archive/2026-11-21-repair-native-run-limits`, with ADR-0207 and its delta requirements synced into the main `limits` and `subflows` specs. `Build` resolves one effective set per registered native, foreign and definition-registered flow from the preset baseline and the last named override, rejects a missing or all-zero set before defaults, and carries the resolved value to the driver, run-scoped middleware, wall clock, subflow budgets and `Explain`; the scheduler clamps to the resolved `MaxParallelTools` and `Fork`/`MapReduce` share one run-tree admission gate. All nine delta scenarios pass in `TestLimitResolutionScenarios` and `TestSubflowFanCap`, and the migration installed permissive test baselines across the core, std, testkit, adapter and example suites so their prior assertions stay unchanged. `task spec` and `task test` are green on every non-container leg; the same unavailable container prerequisites and absent `golangci-lint` are recorded as incomplete.

`repair-native-recovery` is archived at `openspec/changes/archive/2026-11-22-repair-native-recovery`, with ADR-0208 and its delta requirements synced into the main `recovery` and `runtime` specs. Recovery selects an explicit runtime first and otherwise derives `runtime.NewNative()` for a resolved native definition, decoding and driving through the same backend; a consumed chained decision routes to the child through the live `subflowResumer` seam and settles the parent from the child outcome, with edits confined to the active request and settlement idempotent across repeated sweeps. The preempted, stale and consumed passes join per-run, discovery and cleanup failures, stop starting candidates on cancellation, and report and count non-race reclaim and resume-lease failures once. Shadow cancellation signals the located run without waiting on the primary session lease. All twelve delta scenarios pass in `TestRecoveryChainParity`, `TestRecoveryBackendAndSweep` and `TestConversationCancelMode`. The closure run added the `TESTS_USE_PODMAN` switch, which routes the container legs through rootless Podman, and reconciled the scenario binding inventory with the owners observed under the full-tag gate stream. `task lint`, `task spec` and `task test` are green with the container legs over Podman; the root race sweep passes 3157 tests across 53 packages, and the four M3-deferred scenarios remain the only gate omissions.

`repair-turn-loop-fidelity` is implemented on the current tree, with ADR-0210 and its requirements synced into the `tools`, `runtime`, `recovery` and `stores` specs. Governed execution errors render `Failed` in history, the journal, the event and the span; provider and partial-append failures are joined; the production-dead `driveTurns` loop and its fields are deleted with every caller rebound to `DriveLifecycle`/`DriveResume`; truncation and repair turns persist before the next model call with run-scoped attempt and allowance state in the message record and the versioned driver record, and a completed model journal entry carries its finish reason so replay re-decides instead of executing a truncated call; `Explain` reports the retry append separately. The spec gate reports `covered=865` with only the four admitted M3 omissions, `task lint`, `task test` and the root race leg are green. Two admissions stay explicit: retry decisions remain caller-supplied hooks because no resolved flow-policy surface exists to bind them, and the cancel-shield contract is witnessed across the `std` middleware and the native lifecycle rather than one integration fixture.
