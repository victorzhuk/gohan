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

The rollout integrated changes from left to right within each row. Publication evidence appears below.

| Order | Changes | Exit witness |
|---|---|---|
| 1 | `repair-openai-stream-wire`, `repair-structured-extraction` | Wire fixtures deliver usage, refusal and cancellation. Extraction validates constrained output and tool arguments across repairs. |
| 2 | `repair-routing-breaker-hedge`, `repair-telemetry-and-eval-bounds`, `repair-long-lived-retention` | Routed attempts respect endpoint admission. Spans close on early exits. Repeated sessions and closed stacks release their tracking state. |
| 3 | `add-run-token-budget`, `govern-recipe-calls` | One invocation charges each measured attempt once. Repairs and successors observe the same limits and telemetry. |
| 4 | `typed-eval-cases`, `add-embedding-port`, `add-speech-ports`, `bump-eino-adapter` | Legacy datasets retain their hashes. Provider fixtures verify provenance, bounds and classified errors. The isolated Eino module passes conformance. |
| 5 | `repair-release-docs-drift` | Reconcile docs and adapter pins with the integrated tree. Verify published versions through a fresh consumer. |

Serialize edits to the OpenAI adapter, model capability, pricing and release tables. Rebase deltas on integrated requirements before sync. Register new scenario IDs and regenerate the types index when each contract lands.

The order-4 adapter releases pin root `v0.4.6`. The root shipped after the order-3 changes and order-4 root-facing changes integrated. The release evidence belongs to `add-embedding-port` task 4.1, `add-speech-ports` task 4.1, `bump-eino-adapter` task 3.1, and `repair-release-docs-drift` task 1.1.

`repair-telemetry-and-eval-bounds` is archived at `openspec/changes/archive/2026-12-08-repair-telemetry-and-eval-bounds`, with ADR-0242 and the synced `telemetry` and `release` specs. The chat span ends once on every model-call exit, the run identity forwards gauge observations through the decorator chain to the sink that supports them, `Online.Shutdown` returns at its deadline and counts an unacknowledged record as unresolved instead of delivered or retried, and judge score parsing ignores list numbering. Ten scenarios are registered. `task spec` exits 0 with `missing_in_scope=0` under the disposable live engines, and `task lint` and `task test` pass on the final tree.

`bump-eino-adapter` is archived with ADR-0247 and the synced `runtime` and `model` specs. The Eino dependency moves to `v0.9.23`, and `NewForeignModel` bridges an Eino chat model as a governed `types.Model` under the fixed-credential exception. Root `v0.4.6` is published and pinned by the checkout and verifier. See [the Eino release tasks](archive/2026-12-10-bump-eino-adapter/tasks.md#3-spec-and-release) for the adapter gate and publication status.

`typed-eval-cases` is archived with ADR-0246 and the synced `release` spec. `evals.Case` accepts structured inputs and expected outputs without changing legacy dataset hashes. `ShadowCaseFlow` consumes typed cases, and `LoadCasesJSONL` streams one case per line with line-numbered errors. The eight scenarios are registered. [Task 4.2](archive/2026-12-10-typed-eval-cases/tasks.md#4-release) records the API check after the Anthropic root pin moved to `v0.4.6`.

`add-embedding-port` is archived with ADR-0244 and the synced `model`, `chains` and `telemetry` specs. Root `v0.4.6` ships `Embedder` with ordered batches and per-vector provenance, plus telemetry, cost and retry steps. OpenAI `v0.1.2` ships the `/v1/embeddings` adapter with order-preserving splitting and fail-closed tenant keys. [Task 4.1](archive/2026-12-10-add-embedding-port/tasks.md#4-spec-and-release) records the release evidence.

`add-speech-ports` is archived with ADR-0245 and the synced `model`, `chains` and `telemetry` specs. The synthesis gate resolved negative and the `Speaker` port was dropped. Root `v0.4.6` ships `Transcriber` with single-source input, blob-reader resolution, URL refusal and audio-seconds accounting. OpenAI `v0.1.2` ships the multipart `/v1/audio/transcriptions` adapter with fail-closed tenant keys. [Task 4.1](archive/2026-12-10-add-speech-ports/tasks.md#4-spec-and-release) records the release evidence.

Root `v0.4.6` published at `e786f60` on 2026-12-10. The annotated tag, GitHub release and module proxy agree on the commit. [`adapter/openai/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.2) and [`adapter/eino/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/eino/v0.1.2) published against root `v0.4.6` and passed fresh public Go proxy consumer builds. Anthropic and ADK Go checkouts and verifier pins also moved to root `v0.4.6`; their published pins can differ until their next releases.

Root `v0.4.7` (`4d91fbb`), [`adapter/openai/v0.1.3`](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.3) (`4d91fbb`) and [`adapter/openai/v0.1.4`](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.4) (`6a18961`) published on 2026-12-11. [`adapter/anthropic/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/anthropic/v0.1.2), [`adapter/adkgo/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/adkgo/v0.1.2), [`adapter/httpapi/v0.1.1`](https://github.com/victorzhuk/gohan/releases/tag/adapter/httpapi/v0.1.1) and [`adapter/mcp/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/mcp/v0.1.2) published on 2026-12-12 at `6a18961` and passed fresh public Go proxy consumer builds. `repair-release-docs-drift` and `enable-unary-openai-and-http-429-retry` are archived.

Root `v0.4.8` (`54604de`) published on 2026-12-13 and passed a fresh public Go proxy consumer build. `repair-long-lived-retention` is archived at `openspec/changes/archive/2026-12-13-repair-long-lived-retention` with ADR-0241 accepted, all four delta specs (`flow`, `model`, `runtime`, `stores`) synced, and all 21 tasks complete — including standalone `GOWORK=off` PostgreSQL full-tag maintenance and Working-tier note retention verification against published root `v0.4.8`.

## Grill 5 implementation order

Baseline audited: `4356bc5`. Full ledger: [`docs/design/review-2026-12-28-grill5-findings.md`](../../docs/design/review-2026-12-28-grill5-findings.md). Integrate four waves from top to bottom; changes within Waves 3 and 4 run in parallel across disjoint package sets except where the shared-file table below serializes them.

| Wave | Changes | ADR | Spec mode | Exit witness |
|---|---|---|---|---|
| 1 | `repair-gates-and-tooling`, `reconcile-normative-contracts` | none, ADR-0252 | `skip_specs: true`, 16 deltas + 6 editorial | `apicheck`, `spec_coverage.py`, `gen_types_index.py`, `adapterverify`, `performance_gate`, and `live_engines.py` pass with zero false-green blind spots; all 12 unfenced ports report `match`; `openspec/scenario_exceptions.json` is `{}`; `core -> internal -> std/testkit` is rejected by `lintbudget`. |
| 2 | `repair-permission-authority-and-erasure`, then `repair-core-lifecycle-and-recovery` | ADR-0253, ADR-0254 | 6 deltas each | Permission fail-closed checks, `Continue()` discriminator, replay auth, takeover fencing, erasure preflight/generation fencing, redaction, and residency pass `-race`; full-buffer stall, cancel persistence, preemption batch, multi-call child suspension, live-progress recovery, cost tree, shutdown, and restart-safe eviction retry pass `-race`. |
| 3 | `repair-std-security-and-governance`, `repair-std-telemetry-and-evals`, `repair-std-runtime-policies-and-recipes` | none, ADR-0255, none | `skip_specs: true`, 2 deltas, `skip_specs: true` | Notice egress enforcement, `TenantKey` fail-closed, `run_skill_script` quoting, taint/guard/redaction recursion, spool rollback/bounds/deadlock-free erasure, `Online` redaction/rollover/calibration, `Truncate`/`cache.Key`/`StablePrefix`/`defRuntime`/`hedge`/`breaker`/`flags`/`state` suites pass `-race`. |
| 4 | `repair-storage-and-postgres-qualification`, `repair-provider-adapters`, `repair-runtime-and-language-adapters`, `repair-interop-and-transport-adapters`, `repair-sandbox-adapters-and-examples` | ADR-0256, ADR-0257, ADR-0258, ADR-0259, none | 1, 1, 2, 2 deltas, `skip_specs: true` | `adapter/postgres` passes `TestMigrations`, dedicated 30m `stores.bloat-bound`, and `just adapters-verify -- -mod adapter/postgres`; provider/runtime/interop/sandbox suites pass `-race`; `just api-check` passes regenerated `adapter/httpapi/gen`; `examples` `engines.*` witnesses exercise real gohan seams offline. |

Wave 1-3 archive handoff: `repair-gates-and-tooling` and `reconcile-normative-contracts` archived at `openspec/changes/archive/2026-12-29-repair-gates-and-tooling` and `archive/2026-12-29-reconcile-normative-contracts`; `repair-permission-authority-and-erasure` at `archive/2026-12-29-repair-permission-authority-and-erasure`; `repair-core-lifecycle-and-recovery` at `archive/2026-12-31-repair-core-lifecycle-and-recovery`; `repair-std-telemetry-and-evals` and `repair-std-runtime-policies-and-recipes` at `archive/2027-01-01-repair-std-telemetry-and-evals` and `archive/2027-01-01-repair-std-runtime-policies-and-recipes`. `repair-std-security-and-governance` closed its Grill 6 Wave 5 follow-up round at revision `25d0458b86` and archived at `archive/2027-01-01-repair-std-security-and-governance`.

### Grill 5 acceptance

Each change requires passing `just lint`, `just spec` and `just test` on the integrated revision, plus its listed checks. Record the revision, commands and results. Missing, skipped, flaky or failed required checks keep the task open. A pending or blocked adapter cannot count as verified.

For each delta, update the owning Contract and conflicting prose alongside the requirement. Bind every scenario ID to an exact-name Go subtest and register it in `openspec/scenarios.json`. Preserve existing owners. For a shared ID, record all approved packages and paths in `openspec/scenario_bindings.json` and require a terminal pass from each owner. Regenerate the types index and overview ledger. Run strict change validation before archive.

Integrate the Wave 1 provenance check with the ID cleanup in one revision. Keep the eight existing exception IDs and their tests. Rename the constructor ID in both the registry and its test. Enable the stricter check only when the ledger passes with no exceptions.

Wave 2 defines the optional store interfaces and tests the memory implementation and absent capabilities. Wave 4 verifies the PostgreSQL implementation against those contracts. Test the eligible candidate in isolation before merging its status change. Require a published compatible root for standalone qualification.

### ADR reservations

| ADR | Change |
|---|---|
| `ADR-0252` | `reconcile-normative-contracts` |
| `ADR-0253` | `repair-permission-authority-and-erasure` |
| `ADR-0254` | `repair-core-lifecycle-and-recovery` |
| `ADR-0255` | `repair-std-telemetry-and-evals` |
| `ADR-0256` | `repair-storage-and-postgres-qualification` |
| `ADR-0257` | `repair-provider-adapters` |
| `ADR-0258` | `repair-runtime-and-language-adapters` |
| `ADR-0259` | `repair-interop-and-transport-adapters` |
| `ADR-0261` | `repair-std-settlement-and-accounting` |
| `ADR-0262` | `repair-declarative-replay` |

### Shared-file serialization

| Shared surface | Serial handoff |
|---|---|
| `tools/spec_coverage.py`, `openspec/scenarios.json`, `docs/design/types.md` | One integration writer at a time; land `reconcile-normative-contracts` ID-less scenario cleanup together with `repair-gates-and-tooling`'s `scan_specs` strict check. |
| `core/conversation.go`, `core/resume.go`, `core/stream_lifetime.go`, `core/recover.go` | `repair-permission-authority-and-erasure` lands before `repair-core-lifecycle-and-recovery`. |
| `std/permission/` | Owned exclusively by `repair-permission-authority-and-erasure` (not Wave 3). |
| `std/telemetry/metrics.go` (`gohan.hedge.fired`/`won`, `successor`) | `reconcile-normative-contracts` fixes label contract in ADR-0252 before `repair-std-runtime-policies-and-recipes` emits hedge/failover metrics. |
| `tools/adapterverify/main.go` (`postgres` status + witnesses) | `repair-gates-and-tooling` fixes parser/timeout plumbing; `repair-storage-and-postgres-qualification` promotes `postgres` from `statusPending` only after isolated verification passes. |
| `docs/backlog.md` | Remove promoted rows only as each owning change archives. |

### Promoted `docs/backlog.md` rows (21 promoted, 5 retained)

| Change | Promoted rows |
|---|---|
| `repair-permission-authority-and-erasure` (5) | Dedicated erasure scope; conditional handoff control writes; fence control and lease admission; fail closed for other absent erasers; separate recreated session erasure generations. |
| `repair-std-telemetry-and-evals` (1) | Narrow the telemetry spool lock. |
| `repair-storage-and-postgres-qualification` (7) | Remove the metadata row lock; align PostgreSQL load authorization; review PostgreSQL erasure evidence; review cross-owner and held-child cascade erasure; fence run creation against session erasure; propagate context to memory cascade dependents; guard PostgreSQL run ID reuse. |
| `repair-runtime-and-language-adapters` (5) | Enforce the governance audit when exporting graphs; map multimodal messages in Eino history; align Eino live and replay tool results; report checkpoint marshal errors; use the current ADK suspension payload. |
| `repair-interop-and-transport-adapters` (2) | Model authentication in OpenAPI; report grants in HTTP erasure. |
| `repair-sandbox-adapters-and-examples` (1) | Reconcile labelled Docker resources after ambiguous create errors. |

Retained in `docs/backlog.md`: detached children with push-based completion (Q25), CaMeL-style planner (Q26), script tier (Q21/Q22), `ToolProgress` event, and erasing journal entries with the subject.

## Grill 6 implementation order

Baseline audited: `8253a94` plus the std-security first round `fc9c371`. Full ledger: [`docs/design/review-2027-01-01-grill6-findings.md`](../../docs/design/review-2027-01-01-grill6-findings.md). Eight read-only lenses produced 58 new findings and 32 deduplicated task issues. Wave 4 tasks were amended in place; three new changes were created. Integrate Waves 5-7 from top to bottom; Wave 6 changes run in parallel across disjoint package sets except where the shared-file table below serializes them. The [Grill 5 acceptance](#grill-5-acceptance) section applies unchanged to every wave.

| Wave | Changes | ADR | Spec mode | Exit witness |
|---|---|---|---|---|
| 5 | `repair-std-security-and-governance` closeout | none | `skip_specs: true` | Reopened tasks 1.1, 2.1, 2.2, 3.2, 4.1-4.4, 5.1 pass `-race`; full-read and file-ref contracts restored; `just lint`, `just spec`, `just test` green; strict validation passes; change archived. |
| 6 | `repair-core-recovery-followups`, `repair-declarative-replay`, `repair-std-settlement-and-accounting`, plus the five Wave 4 changes | ADR-0261, ADR-0262; Wave 4: ADR-0256..0259 | `skip_specs: true`; 1 delta; 2 deltas; Wave 4 modes per the Grill 5 table | core-1..7 and std-1..9 witnesses pass `-race`; Wave 4 exit witnesses per the Grill 5 table with the amended clauses; dedicated 30m `stores.bloat-bound` lane; `adapter/postgres` re-qualified through isolated `just adapters-verify`. |
| 7 | Integration and release qualification | none | sync | All new scenario IDs registered with terminal owner passes; types index and overview ledger regenerated; promoted backlog rows consumed; CHANGELOG `[Unreleased]` complete; all Wave 5-6 changes archived; `just test-race` CI legs, `just api-check`, and `just adapters-verify` green. |

Wave 6 starts only after Wave 5 archives: `std/sandbox/` ownership hands off to the sandbox change's overflow-routing clause (sbx-5). Within Wave 6, write ADR-0256..0259 before the dependent Wave 4 implementation tasks, and ADR-0261/0262 before their deltas' implementation tasks. Each change is one sprint unit with a single outcome owner; dispatch Wave 6 units in parallel under the serialization table.

### Grill 6 shared-file serialization

| Shared surface | Serial handoff |
|---|---|
| `core/chains/limits.go` | `repair-core-recovery-followups` owns (core-6). `repair-std-settlement-and-accounting` fixes std-6 in `std/assembly.go` only and reads `limits.go`. |
| `core/definition_options.go`, `std/flow/defrun.go` | `repair-declarative-replay` owns. Core followups must not edit them. |
| `std/journal.go`, `std/verify.go` | `repair-std-settlement-and-accounting` owns (std-5). Declarative replay scopes journal IDs in `defrun.go` only. |
| `std/sandbox/`, `std/outputs/`, `std/tool/exec/` | Wave 5 owns until archive; Wave 4 sandbox task 2.2 stderr routing lands after. |
| `core/stores/` | Wave 4 storage owns; core followups and settlement read only. |
| `openspec/scenarios.json`, `docs/design/types.md`, `docs/backlog.md`, `CHANGELOG.md`, `IMPLEMENTATION_ORDER.md` | One integration writer at a time. |

### Grill 6 ADR reservations

| ADR | Change |
|---|---|
| `ADR-0261` | `repair-std-settlement-and-accounting` (telemetry cache-hit `version` label; chains failover label parenthetical) |
| `ADR-0262` | `repair-declarative-replay` (CallFlow cycle rejection at admission) |

### Grill 6 wave 6 status (2027-01-01)

Wave 6 implementation and the integration join landed in `3a4657222d` (code, scenario registration, bindings, overview ledger, types index, CHANGELOG) and `90c0db3a34` (archive). `just lint`, `just test`, and `just spec` are green: 1222 registered scenarios, 1215 covered, `missing_in_scope=0`, `failed_legs=0`; the `-race` lane over `core/`, `std/`, `testkit/` passes. Seven changes archived: core-recovery-followups, declarative-replay, std-settlement-and-accounting, provider-adapters, runtime-and-language-adapters, interop-and-transport-adapters, sandbox-adapters-and-examples. The docker non-short conformance regressions (exec-timeout kill probe, egress fixture networks) are fixed and the full docker lane passes.

Storage hardening landed in `44fef22475`: tasks 3.2-3.5 (erasure, locking, cursor owner binding, journal replay window, reap retention, rollback cancellation, `RegionProvider`, session hold audit) and 4.3 (dedicated bloat lane). The 1M soak now passes in ~4m: the strict control's quadratic cost came from the partial `(session_id) WHERE state=0` index under one shared session; a per-cycle session fixture makes it linear. `just lint`/`just test`/`just spec` stay green; the postgres-full, docker-live, redis-full, and stores/storetest `-race` qualification lanes pass.

Wave 7 exit reached. Root `v0.4.9` published (carries `types.DeltaSignature` and the new core/stores erasure-generation, run-eviction, conditional-control, and run-progress interfaces); the anthropic, postgres, and httpapi pins are bumped to `v0.4.9` in both apicheck `expectedRootVersions` and adapterverify `expectedRoots`. `just api-check` passes. `just adapters-verify -- -mod adapter/postgres` passes the isolated candidate against `v0.4.9` (full non-short conformance including the bloat soak and the restored `TestOutputsForkCascade`). The full `just test-race` workspace lane is green (89 packages, no races).

`repair-storage-and-postgres-qualification` task 6.2 is satisfied and the change archived; the 7 consumed backlog rows were already removed in the wave-6 commit. All eight wave-6 changes are archived. The dedicated bloat qualification lane (`just test-bloat`, `just spec-qualification`, the CI `bloat-soak` job) runs the 1M soak non-short; the fast gate stays `-short`.
