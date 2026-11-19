# pr-review — offline diff review with release evals

Review a fixture diff the way the catalog row describes it: `flow.MapReduce`
fans the hunks out to a `flow.Judge`-scored child flow under a review
rubric, the reduce phase folds the judgments into a brief, and one governed
`flow.Extract` call renders the summary. Every registered tool is
`types.ReadOnly`, the judged suite replays from a committed cassette in
strict mode, and the release surfaces — tolerance-band gating, `pass@k` /
`pass^k`, version drift and the shadow challenger — compose over the same
fixture. Nothing reaches the network: no credential, no daemon, no
container; every model turn, tool result and store is an in-process
fixture.

The example composes the shipped public paths (`gohan.Build`,
`flow.MapReduce`, `flow.Judge`, `flow.Extract`, `evals.Shadow`,
`evals.DefaultGate`, `gohantest.Replay`) and implements no shipped
behavior. The one piece of example-local math is the `pass@k` / `pass^k`
estimator, because no shipped helper exists (see the blocked section).

## Run it

```
go -C examples run ./pr-review
```

## Test it

```
go -C examples test -json -short -timeout 2m ./pr-review/... -run '^TestPRReviewOffline$'
```

Both commands run offline. The cassette replay pins
`GOHAN_CASSETTES=strict` inside the test, so the suite fails rather than
silently replaying by turn.

## Requirements → scenario ids

Every row cites the requirement it exercises and the subtest that owns it.
The example registers no scenario id, so the Scenario id cell reads `no id
of its own`.

| Requirement | Scenario id | Owning subtest | Example reaches it |
|---|---|---|---|
| `flow` — Judge as decider and the `flow.MapReduce[In, Mid, Out](child, reduce, opts...)` composition recipe (`openspec/specs/flow/spec.md`, requirement "Judge as decider", scenario `flow.judge-decider-score`, recipe table row for `MapReduce`) | no id of its own | `TestPRReviewOffline/mapreduce-hunks-judge` | `flow.MapReduce` fans the three fixture hunks out to a `flow.Judge`-scored child (`flow.Judge[string](stack, profile, rubric)`), the wave returns one mid-result per hunk in input order with the fixture's judged scores, and the governed summary call lands the fixed summary text. The subtest asserts the fixture's own scores and summary; it does not assert wave concurrency caps or partial-collection behavior. |
| `stores` — exactly-once tool effects, journal reservation and completion (`openspec/specs/stores/spec.md`, requirement "Exactly-once tool effects"; the ReadOnly skip rule is the shipped `std.Journal` contract with `WithJournalSpecs`) | no id of its own | `TestPRReviewOffline/read-only-pays-nothing` | A run whose only tool is `types.ReadOnly` completes with zero journal entries (`ByFingerprint` and `Unknown` both empty) and no audit record carrying `Effect: types.SideEffect`; the comparison run with one scripted `SideEffect` call journals exactly one `Completed` entry and its audit carries a side-effect decision. The audit records are written by the example's decider (the shipped `kafka-refunds` idiom); the core native path itself writes no tool-outcome audit record, so the subtest asserts the journal skip and the audited decision, not a shipped tool-outcome audit. |
| `model` — the profile pins the validated version (`openspec/specs/model/spec.md`, "Version MUST pin the exact model the profile was validated against") with the ADR-0068 record/replay contract (`docs/adr/0068-record-replay-keyed-by-hash-of-the-assembled-request.md`) | no id of its own | `TestPRReviewOffline/strict-replay-pinned-version` | The committed `testdata/pr-review-cassette.json`, recorded at the pinned `2026-06` fixture version, replays the whole judged suite under `gohantest.ModeStrict` and reproduces the scripted scores and summary across the four recorded calls; an unrecorded request is refused with the strict-replay error, and `testdata/pr-review-stale.json`, recorded at `2025-11`, is refused at `gohantest.Replay` with both versions named. The cassettes are fixture artifacts recorded from the scripted model, not provider traffic. |
| `release` — Evals, delta gate bands (`openspec/specs/release/spec.md`, requirement "Evals", scenario `release.delta-gate`) | no id of its own | `TestPRReviewOffline/tolerance-band-evals` | `evals.DefaultGate(0.90).Decide` lands the spec scenario's candidates in their bands: 0.84 in `GateFail`, 0.87 in `GateNeedsReview`, 0.89 in `GatePass`. The subtest does not exercise the `MinScore` alternative or the judge median and spread half of the requirement. |
| ADR-0068 evals contract — `pass@k` and `pass^k` (`docs/adr/0068-record-replay-keyed-by-hash-of-the-assembled-request.md`; also listed in `docs/design/testing.md`) | no id of its own | `TestPRReviewOffline/pass-at-k` | The example runs the same judged suite four times over its fixture, records the per-run score vector, and computes the standard unbiased estimators at k=2 in exact rational arithmetic: hunk one 1 and 1, hunk two 5/6 and 1/6, hunk three 1 and 1, suite means 17/18 and 13/18, all asserted exactly. No capability spec declares a `pass@k` requirement and no shipped estimator exists; the estimator lives in this example's `main.go`. |
| `model` — version drift (`openspec/specs/model/spec.md`, scenario `model.version-drift`) | no id of its own | `TestPRReviewOffline/version-drift-detection` | A fixture whose served `types.Usage.ModelVersion` (`2026-07-rc1`) differs from the pinned profile version fails the `Caps.StrictVersion` run with a `*types.ModelError` of class `types.ClassVersionDrift` naming both versions, before any assistant message commits to the session log; the same drift under `StrictVersion: false` completes the run, counts `gohan.model.version_drift` once with the served version as attribute, and the output commits. The subtest runs one profile with no fallback endpoint, so it does not observe the fail-over half of the scenario. |
| `release` — shadow-run orchestration serves no caller (`openspec/specs/release/spec.md`, requirement "Shadow-run orchestration serves no caller", scenarios `release.shadow-scripted-suite` and `release.shadow-no-caller-serving`) | no id of its own | `TestPRReviewOffline/shadow-challenger` | `evals.Shadow` runs the champion and challenger flows over the three fixture cases with no caller transport: the report is `SourceScripted`, carries both release ids, one judge fingerprint and one pairwise row per input with score deltas (+0, -0.05, +0) and empty tool-sequence diffs. The rows are scored from the judgments the flows report through `ShadowOutcome.History`; the subtest does not exercise journal replay (`release.shadow-replayed`) or suppression (`release.shadow-suppressed`), which need a governed conversation under shadow mode. |

## Public paths the example calls

| Path | Use |
|---|---|
| `gohan.Build` with `std.Defaults()`, `gohan.WithStores`, `gohan.WithModels`, `gohan.WithNativeAgent` | the stack: fixture stores, the scripted model and the native `pr_review` definition |
| `gohan.NativeSpec` (`Request`, `Profile`, `Assemble`, `Tools`, `ToolChain`, `Decider`) | the governed native definition the read-only and drift runs drive |
| `gohan.NewNativeConversation` with `WithConversationRuns`, `WithConversationEventLog`, and `conv.Send` | the governed native runs |
| `gohan.FlowFunc` | the judge-scored child flow |
| `flow.MapReduce` with `flow.WithParallelism` | the hunk fan-out |
| `flow.Judge` | the rubric-scored decider over each hunk |
| `flow.Extract` | the governed summary call and the strict-refusal probe |
| `std.Journal` with `std.WithJournalSpecs` in a `chains.ToolChain` `KindJournal` step | the journal middleware the read-only comparison installs |
| `std.CanonicalFingerprint` | the fingerprint the journal assertions read back |
| `testkit/gohantest.NewFakeTool` | the ReadOnly and SideEffect tool doubles |
| `testkit/gohantest.Record` / `Replay` / `ModeStrict` | the committed cassettes and their strict replay |
| `evals.DefaultGate`, `Gate.Decide`, `GateFail`, `GateNeedsReview`, `GatePass` | the tolerance bands |
| `evals.Shadow`, `ShadowRun`, `Side`, `Case`, `SourceScripted`, `Evaluator` | the shadow comparison |
| `types.WithPrincipal`, `types.WithTelemetry` | the fixture principal and the drift counter capture |
| `stores.NewMemorySessionLog`, `NewMemoryRuns`, `NewMemoryEventLog`, `NewMemoryAuditLog`, `NewMemoryJournal` | the in-process stores |
| `std.ExplainHandler` | the `explain` subcommand |

## Fixtures

| Fixture | Content |
|---|---|
| fixture hunks (`fixtureHunks`) | three diff hunks; their exact text is the identity the fixture model scores by |
| scripted model (`reviewModel`) | stateless over the request text: judge calls answered `{"score": ...}` from the run's score vector, the summary call answered with the fixed summary JSON; one instance serves concurrent children and repeated runs alike |
| score vectors (`suiteRunScores`, `championRunScores`, `challengerRunScores`) | the per-run judged scores the pass@k suite records and the two shadow releases serve |
| drift model (`newDriftModel`) | a governed run whose final chunk reports `Usage.ModelVersion` `2026-07-rc1`, with `Caps.StrictVersion` on or off |
| tool script (`toolScript`) | one governed tool call, then a closing reply — served to the read-only and side-effect runs |
| fixture tools | `read_diff` and `read_style` (`types.ReadOnly`), `apply_review_label` (`types.SideEffect`), all through `gohantest.NewFakeTool` |
| fixture decider (`fixtureDecider`) | allows every fixture call and audits each decision with its declared effect |
| fixture principal | tenant `local`, subject `reviewer` |
| drift telemetry (`driftTelemetry`) | an in-process `types.Telemetry` capturing `gohan.model.version_drift` |
| shadow scorer (`hunkScorer`) | deterministic `evals.Evaluator` over the judged score the flow reports |
| cassettes | `testdata/pr-review-cassette.json` (recorded at `2026-06`) and `testdata/pr-review-stale.json` (recorded at `2025-11`), generated once from the scripted fixture and never rewritten by the tests |

## `explain`

```
go -C examples run ./pr-review explain
```

Prints the JSON `std.ExplainHandler` serves for the `pr_review` flow, with
no provider call and no run budget spent. The output is raw JSON when
stdout is not a terminal and pretty-printed otherwise.

## Blocked and unmet

| Prerequisite | State | Unblock condition |
|---|---|---|
| provider-live run of the review flow | blocked: no provider credential exists in the repository or in CI, and the example claims no live leg | provider credentials supplied to the repository secret store and bound in the scheduled live workflow |
| shipped `pass@k` / `pass^k` helper and capability requirement | unmet: ADR-0068 and `docs/design/testing.md` name the metrics, but no capability spec declares them and no shipped estimator exists, so the example computes them locally | a shipped estimator in `std/evals` or a `release` requirement that owns the metric, whichever lands first |
| shadow rows with governed-conversation evidence | partial: the shadow flows report their judgments through the documented `ShadowOutcome.History` seam, so the rows carry score deltas and release identities but empty tool-sequence diffs and no journal-replay or suppression legs | a shadow run over a governed conversation in `types.Shadow` mode, which this example's scripted flow shape does not drive |
| cassette fidelity against a real provider | the committed cassettes are fixture artifacts recorded from the scripted model; they prove strict replay and version pinning, not provider agreement | provider credentials and one recorded session against the pinned provider version |
