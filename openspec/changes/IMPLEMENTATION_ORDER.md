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

Order 20, `repair-turn-loop-fidelity`, is archived at `openspec/changes/archive/2026-11-25-repair-turn-loop-fidelity`, with ADR-0210 and synced `tools`, `runtime`, `recovery` and `stores` specs. Governed execution failures now record `Failed`, provider and partial-history errors are joined, and the tests drive the production lifecycle. Truncation and repair turns persist before the next call with replayable attempt state, and `Explain` counts that retry append separately. Two admissions remain: retry decisions are caller-supplied because there is no resolved flow-policy seam, and cancel shielding is witnessed across `std` middleware and the native lifecycle rather than in one integration fixture.

Order 21, `repair-model-call-supervision`, is archived at `openspec/changes/archive/2026-11-25-repair-model-call-supervision`, with ADR-0212 and synced `model`, `telemetry` and `chains` specs. Recipe attempts share stream supervision. Positive limits apply per selected profile and provider credential through stream completion, with cancellation and metrics for queued calls. `Explain` uses a side-effect-free preview and reports samples unavailable without a safe preview contract.

Order 22, `repair-postgres-storage-bounds`, is archived at `openspec/changes/archive/2026-11-25-repair-postgres-storage-bounds`, with ADR-0213 and the synced `stores` spec. Ordered message rows support a rolling bridge, reconciled cutover and bounded row-only appends. Purge selects and rechecks candidates without loading history. Migration validation preserves immutable `00003` and rejects new unmarked files. The retirement migration is staged outside the embedded set. The operator still proves fleet compatibility and row completeness at promotion.

Order 23, `repair-boundary-admission`, is archived at `openspec/changes/archive/2026-11-25-repair-boundary-admission`, with ADR-0209 and synced `taint`, `agui` and `suspension` specs. Request tools pass the combined-set taint check. The AG-UI host authorizes each request for the server principal. Checkpoint errors omit token material, and PostgreSQL cursors preserve snapshot semantics with an untrusted ordinal.

Order 24, `repair-transport-fidelity`, is archived at `openspec/changes/archive/2026-11-25-repair-transport-fidelity`, with ADR-0211 and synced `model` and `identity` specs. Adapters refuse unresolved attachments, validate opt-in OpenAI priority encoding and report cache-break drops. HTTP authentication distinguishes classified infrastructure failures from rejections. Entropy failures retain fail-closed behavior.

Order 25, `repair-published-surface`, is archived at `openspec/changes/archive/2026-11-25-repair-published-surface`, without an ADR or spec delta. Docs reflect the adapter and release inventory and executable quickstart. Lint enforces example import boundaries. Prompt validation, failover classification and tool output defaults each use their shared rule.

## Third grill wave (2026-11-25)

Packet numbers identify changes and ADR reservations. Integrate six sequential, undated sprints in the order below. Sprint membership orders integration within each sprint. Independent preparation is allowed, but overlapping edits have one writer at a time. All exit witnesses are future application evidence, not planning results.

| Sprint | Ordered members | Exit witness |
|---|---|---|
| `grill3-01-admission` - 01: Gate and session admission | 35, 27 | The all-legs control succeeds. A named failed or missing leg fails the pipeline even if the consumer exits zero. An authorized owner reads and writes. Denied callers see no payload and cause no write. |
| `grill3-02-run-storage` - 02: Run and storage integrity | 26, 29 | Suspension and resume preserve compatible state. Retry and conflict behavior agree across stores. Both real full-tag PostgreSQL and Redis lanes emit terminal passes. |
| `grill3-03-model-policy` - 03: Model boundary and accounting | 28, 30 | Provider wire and request witnesses preserve content or return the specified refusal. Hedge usage charges the correct run without double charging. |
| `grill3-04-structure` - 04: Behavior-preserving simplification | 32, 31 | Targeted parity and race checks preserve history, cancellation and close semantics. Neither `skip_specs` packet adds behavior. |
| `grill3-05-contracts` - 05: Tool and store contract guards | 33 | Explicit read-only differs from omission. Active-run discovery and lease probes distinguish success, absence and failure. |
| `grill3-06-surface` - 06: Public surface and documentation | 34, then 36 | The wave-wide v0 API inventory enumerates intended additions, removals and signature changes, including graph constructors and untagged modules. Docs and live links describe the integrated tree. `task api:check` alone is not that inventory. |

| Packet | Change | ADR | Immediate integration predecessors |
|---|---|---|---|
| 26 | `repair-run-integrity` | 0214 | None |
| 27 | `repair-identity-seams` | 0215 | None |
| 28 | `repair-runtime-adapter-fidelity` | 0216 | `repair-identity-seams`, `repair-run-integrity` |
| 29 | `repair-provider-store-parity` | 0217 | None |
| 30 | `repair-std-policy-ownership` | 0218 | `repair-run-integrity`, `repair-provider-store-parity` |
| 31 | `simplify-std-services` | none | `repair-std-policy-ownership` |
| 32 | `simplify-core-structure` | none | `repair-run-integrity`, `repair-identity-seams`, `repair-runtime-adapter-fidelity` |
| 33 | `repair-contract-guards` | 0219 | `repair-identity-seams`, `simplify-core-structure` |
| 34 | `enforce-core-budget` | 0220 | `repair-runtime-adapter-fidelity`, `repair-provider-store-parity`, `repair-std-policy-ownership`, `simplify-std-services`, `repair-contract-guards` |
| 35 | `repair-verification-gates` | none | None |
| 36 | `repair-repository-docs` | none | `enforce-core-budget`, `repair-verification-gates` |

| Shared surface | Serial handoff |
|---|---|
| Shared verification floor, Taskfile and gate default | 35 establishes the floor first. 36 verifies the resulting commands and default without repeating the edits. |
| M4 integration blocker | The producer's positive control does not clear the M4 gate. A nonzero raw M4 result blocks any gate-dependent closeout and the next sprint's integration. Preserve the four existing admissions until their witnesses pass or an approved decision supersedes the milestone policy. |
| HTTP API and AG-UI fixtures | If 35 changes fixture wiring, pass the resulting fixtures to 28. |
| `core/drive_turn.go`, `core/stream_lifetime.go`, `core/foreign_conversation.go`, `core/native_conversation.go`, `core/preemption.go`, `core/recover.go` | 26 owns continuation, resume strategy and subflow effect derivation. 32 preserves the repaired continuation, fresh foreign accounting, native constructor refusal and abandonment stop reason through their original lifecycle tests. |
| `core/inspect.go`, `core/conversation.go`, `core/resume_validation.go` | 27 owns session admission. 32 removes the package-only `core/resume_validation.go` and keeps its test. 33 integrates the lease and resume guards after both. |
| Transport and model touchpoints under `core` and `std` | 28 integrates before 30 where they overlap. |
| `core/types/errors.go` and hedge behavior | Serialize error changes 29 -> 30 -> 34. Preserve the 30 hedge witnesses at the active sink seam in 34. |
| Grant refusal identity | 30 adds `core/permission.ErrGrantRefused` and redefines `std/permission.ErrGrantRefused` as the same sentinel. 34 records both, including the redefinition that a signature diff does not show. |
| `std/telemetry/spool_delivery.go`, `std/evals/online.go` | 30 -> 31. Retain independent pipeline and WAL delivery transitions. |
| `docs/design/architecture.md` | 33 owns resume and lease-probe language. 34 then owns the budget cutover. 36 owns the entry docs and verifies the integrated architecture. |
| `CHANGELOG.md`, scenario registry, binding approvals, overview and generated types index | One integration writer admits each packet in order and verifies the shared files against the current tree. |

Release readiness needs isolated pinned-module evidence. A workspace pass, a local tag or a manifest entry does not establish that a compatible release exists.

Order 35, `repair-verification-gates`, is archived at `openspec/changes/archive/2026-11-26-repair-verification-gates`, with ADR-0221 and the synced `subflows` spec. `task spec:gate` defaults to `M4` and shares one nineteen-leg producer with `task spec:coverage`, so a failed or missing leg fails the pipeline. An eligible synchronous native child now drives the run and session its call boundary assigned, and only its recorded `MaxCost` warning reaches the parent's live and replayed stream. Under provisioned Kafka 4.4.0, Temporal 1.10.1 and Zeebe 8.8.48, the three live-engine witnesses and `subflows.child-events` pass, and the raw M4 gate exits 0 with `missing_in_scope=0`. `task lint`, `task tools:test` and the Python tooling suite on CPython 3.12 pass on the final tree.

`final-grill-and-root-v0-4-2` is archived at `openspec/changes/archive/2026-12-02-final-grill-and-root-v0-4-2`. Root `v0.4.2` published at `f032459`. Root `v0.4.3` and adapter `v0.1.1` releases for `adkgo`, `agui`, `anthropic`, `cel`, `docker`, `eino`, `mcp` and `openai` published at `f355fb8`. Fresh public Go proxy consumers built both root releases and all eight adapter patches without replacements or direct fallback. Both root quickstarts ran. Anthropic and OpenAI pin root `v0.4.2`; the other six pin `v0.4.1`. PostgreSQL and E2B remain untagged. [Release and consumer evidence](../../docs/design/review-2026-11-30-final-grill-findings.md#release-evidence).

`review-fixes-and-root-v0-4-3` is archived at `openspec/changes/archive/2026-12-02-review-fixes-and-root-v0-4-3`. Review fixes B1–B8 landed in `f610078..c174978` and passed the local integration floor, PR #6 checks, and exact-SHA master CI at `f355fb8`. Root `v0.4.3` and `v0.1.1` releases for `adkgo`, `agui`, `anthropic`, `cel`, `docker`, `eino`, `mcp`, and `openai` published at `f355fb8` and passed fresh public Go proxy consumer builds; publication evidence landed in `71b12d2`. [Release and consumer evidence](../../docs/design/review-2026-11-30-final-grill-findings.md#release-evidence).

Root `v0.4.4` published at `c45305f` and root `v0.4.5` at `d7b645f`, both on 2026-12-03. `v0.4.4` carries the post-`v0.4.3` review fixes `03d45f6`, `a1d5e51`, `bbfee85`, `4c79fa2` and `4447068`, with their changelog recorded at `1941670`; `v0.4.5` carries `51ff6a9` (checkpoint budget and completion hooks restored across recovery, resumed runs tracked so cancellation reaches the active lease holder), matching `openspec/changes/archive/2026-12-03-cancel-active-resumes`. Neither release is owned by a change package row; `repair-release-docs-drift` reconciles the docs, pin tables and publication history to both.

## Grill 4 implementation order

All twelve changes are proposed. Integrate changes from left to right within each row.

| Order | Changes | Exit witness |
|---|---|---|
| 1 | `repair-openai-stream-wire`, `repair-structured-extraction` | Wire fixtures deliver usage, refusal and cancellation. Extraction validates constrained output and tool arguments across repairs. |
| 2 | `repair-routing-breaker-hedge`, `repair-telemetry-and-eval-bounds`, `repair-long-lived-retention` | Routed attempts respect endpoint admission. Spans close on early exits. Repeated sessions and closed stacks release their tracking state. |
| 3 | `add-run-token-budget`, `govern-recipe-calls` | One invocation charges each measured attempt once. Repairs and successors observe the same limits and telemetry. |
| 4 | `typed-eval-cases`, `add-embedding-port`, `add-speech-ports`, `bump-eino-adapter` | Legacy datasets retain their hashes. Provider fixtures verify provenance, bounds and classified errors. The isolated Eino module passes conformance. |
| 5 | `repair-release-docs-drift` | Reconcile docs and adapter pins with the integrated tree. Verify published versions through a fresh consumer. |

Serialize edits to the OpenAI adapter, model capability, pricing and release tables. Rebase deltas on integrated requirements before sync. Register new scenario IDs and regenerate the types index when each contract lands.

Root release `v0.4.6` is the root the order-4 adapter tags pin. No change package cuts it: the one integration writer who admits the shared packets (changelog, scenario registry, generated types index) cuts root `v0.4.6` after the order-3 root changes and the order-4 root-facing packets integrate, before the first order-4 adapter tag. Every release task that says "release `adapter/<name>` after the root module" (`add-embedding-port` 4.1, `add-speech-ports` 5.1, `bump-eino-adapter` 3.1) pins that release; `repair-release-docs-drift` task 1.1 then confirms the published root by the GitHub release, peeled annotated tag and module-proxy metadata, and its pin-table tasks reconcile to it.

`repair-telemetry-and-eval-bounds` is archived at `openspec/changes/archive/2026-12-08-repair-telemetry-and-eval-bounds`, with ADR-0242 and the synced `telemetry` and `release` specs. The chat span ends once on every model-call exit, the run identity forwards gauge observations through the decorator chain to the sink that supports them, `Online.Shutdown` returns at its deadline and counts an unacknowledged record as unresolved instead of delivered or retried, and judge score parsing ignores list numbering. Ten scenarios are registered. `task spec` exits 0 with `missing_in_scope=0` under the disposable live engines, and `task lint` and `task test` pass on the final tree.

`bump-eino-adapter` is archived at `openspec/changes/archive/2026-12-10-bump-eino-adapter`, with ADR-0247 accepted and the synced `runtime` and `model` specs. The eino pin moves from v0.9.1 to v0.9.23 and `NewForeignModel` bridges an eino chat model as a governed `types.Model` under the fixed-credential exception to the provider-keys rule. Eleven scenarios are registered and their exact subtests pass in the adapter module; the module short suite, lint, the bridge race sweep and the eino API comparison against `adapter/eino/v0.1.1` are green. Tasks 1.3 and 3.1 stay unchecked with their exact unblock condition: the isolated published-dependency verification and the adapter patch release wait on root `v0.4.6` publication and the verifier's expected-root move, because committed adapter tests already use root surface no published root carries.

`typed-eval-cases` is archived at `openspec/changes/archive/2026-12-10-typed-eval-cases`, with ADR-0246 accepted and the synced `release` spec. `evals.Case` carries structured inputs and expecteds beside the string fields with raw-over-string precedence, `ShadowCaseFlow` is the typed seam a structured case drives, and `LoadCasesJSONL` streams one case per non-empty line with line-numbered decode errors; the dataset hash stays byte-identical for legacy arrays and excludes `Meta`. Eight scenarios are registered and their exact subtests pass in `std/evals`; `task lint`, `task spec` and `task test` are green on the final tree, with the M4 gate at `missing_in_scope=0` under the disposable live engines. Task 4.2 stays unchecked with its exact unblock condition: the full `task api:check` sweep fails at `adapter/anthropic` on pre-existing root-publication drift (`types.IsGovernedModelOptionKey` undefined against its pinned published root), the root-module comparison lists no `std/evals` entry, and the sweep unblocks when root `v0.4.6` publishes and the adapter pins move.

`add-embedding-port` is archived at `openspec/changes/archive/2026-12-10-add-embedding-port`, with ADR-0244 accepted and the synced `model`, `chains` and `telemetry` specs. The `Embedder` port ships in `core/types` with ordered batches and per-vector provenance, `std` ships the embed telemetry, cost and retry steps over the run ledger, and `adapter/openai` serves `/v1/embeddings` with declared per-request limits, order-preserving splitting and fail-closed tenant keys. Nineteen scenarios are registered and their exact subtests pass in the adapter, std and shared conformance suites; `task lint`, `task spec` and `task test` are green on the final tree, with the M4 gate at `missing_in_scope=0` under the disposable live engines. `task api:check` reports no new incompatibility; the `adapter/anthropic` load failure against the published root pin predates this change and clears at root `v0.4.6`. Task 4.1 stays unchecked with its exact unblock condition: the sync half is complete, and the adapter pin move, expected-root update, isolated adapter verification and `adapter/openai` patch tag wait on root `v0.4.6` publication.

`add-speech-ports` is archived at `openspec/changes/archive/2026-12-10-add-speech-ports`, with ADR-0245 accepted and the synced `model`, `chains` and `telemetry` specs. The synthesis gate resolved negative and the `Speaker` port is dropped (user approved 2026-12-10); the `Transcriber` port ships in `core/types` with single-source audio input, blob-reader resolution and URL refusal, `std` ships the transcribe telemetry and cost steps over the run ledger's audio-seconds counter, and `adapter/openai` serves `/v1/audio/transcriptions` with `gpt-transcribe` declared, multipart upload and fail-closed tenant keys. Twelve scenarios are registered and their exact subtests pass in the adapter, std and shared conformance suites; `task lint`, `task spec` and `task test` are green on the final tree, with the M4 gate at `missing_in_scope=0` under the disposable live engines. `task api:check` reports no new incompatibility; the `adapter/anthropic` load failure against the published root pin predates this change and clears at root `v0.4.6`. Task 4.1 stays unchecked with its exact unblock condition: the sync half is complete, and the adapter pin move, expected-root update, isolated adapter verification and `adapter/openai` patch tag wait on root `v0.4.6` publication.

Root `v0.4.6` published at `e786f60` on 2026-12-10: the annotated tag peels to the cut commit, the GitHub release is live, and the module proxy serves `v0.4.6.info` at that hash. It carries the integrated order-3 and order-4 root surface, including the embedding and transcription ports. The order-4 adapter release halves stay open with their recorded unblock conditions: the openai and eino pin moves, expected-root updates, isolated adapter verification runs and patch tags follow this publication, and the `adapter/anthropic` `task api:check` load failure clears when the adapter pins move.
