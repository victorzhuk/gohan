# Release safety: shadow runs, release identity, evals

Capability: `release` · Spec v1.3 (ADR-0127) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

Makes a change to a prompt, model, tool, skill or chain observable and reversible: every run knows which release and variant produced it, a challenger can run against live traffic without side effects, and the `evals` module gates merges and samples production. Rollback itself stays with the flags provider. Out of scope: traffic splitting and automatic promotion.

## Contract

### Core: run mode

```go
type RunMode int

const (
	Primary RunMode = iota
	Shadow
)
```

```go
var ShadowSuppressed = &ToolError{Kind: Permanent, Message: "shadow run: call suppressed"}
```

`AgentRun.Mode` (default `Primary`). In `Shadow`:

1. `ReadOnly` tools execute normally.
2. `Idempotent` and `SideEffect` tools are answered from the primary run's `Journal` when an entry with the same `CallKey` and matching fingerprint exists (`Replayed: true`); otherwise the call returns `ToolResult{Outcome: Failed, Error: ShadowSuppressed}` and the model continues.
3. The shadow run reads the primary session's history but appends to a shadow session `<session>/shadow/<runID>`; it never writes the primary `SessionLog`, `Journal` or `AuditLog`. Its `Runs` record carries `Mode: Shadow`; it never takes the primary lease.
4. Every shadow event and span carries `mode=shadow`; shadow cost is charged to `CostTags.Feature + "/shadow"` and counted against its own `RunLimits`, never the primary tree budget.
5. Suspensions in shadow are terminal: a shadow run that would suspend finishes with `Done{Reason: ShadowSuspended}`.

### Core: release identity

```go
type ReleaseManifest struct {
	Models      map[string]string
	Prompts     map[string]string
	Tools       map[string]string
	Skills      map[string]string
	Chains      map[string]string
	Definitions map[string]string
}

func (m ReleaseManifest) ID() string
```

`Build` computes the manifest (profile `Version`s, `PromptSet` and resolved `PromptRef` hashes, tool and skill hashes from the pinned manifest, chain preset hashes, `flowdef` definition hashes) and its `ID` (hash of canonical JSON). `RunInfo` gains `ReleaseID` and `Variant`; `Variant` is the value of the frozen rollout flag named by `agent.VariantFlag(key)` (empty when none). Both appear on every span, audit record, `Done` metadata, `Explain`, and as attributes on every `gohan.*` metric. `Stack.Manifest()` (Q15) returns the `ReleaseManifest`.

### `evals` module

- **Datasets**: cases are `{Input|InputRaw, Expected|ExpectedRaw?, Meta?, Tags}` — `input` and `expected` accept a JSON string, decoding into the string fields, or any other JSON value, decoding into the raw fields — in array files or JSONL files (one case per non-empty line) with a SHA-256 recorded in the suite; a suite fails if a dataset hash changes without the recorded hash being updated. Recommended composition is documentation, not enforced.
- **Delta gating**: `evals.Gate{Baseline, HardBlock: -0.05, Review: -0.02}`; a candidate score below `Baseline+HardBlock` fails, between `HardBlock` and `Review` returns `NeedsReview`, above passes. Absolute thresholds remain available (`MinScore`). A `NaN` score or comparison fails the gate.
- **Judges**: `Decider`s at temperature 0 with pinned `Version`; `evals.Judge{Repeat: 3}` takes the median and flags cases whose spread exceeds `0.10` as `Unstable`; judge fingerprint (profile version + instruction hash) is recorded in the report.
- **Shadow runner**: `evals.Shadow(champion, challenger Flow, inputs)` runs both — from recorded inputs (cassettes) or live, with the challenger in `Shadow` mode — and reports pairwise per input (score delta, tool-sequence diff, cost, latency), never aggregate-only. Each error-free side supplies completion evidence to the scorers. Cancellation stops scoring and returns the context error.
- **Import**: `evals.Import(ctx, h stores.History, opts ...ImportOption) ([]Case, error)` turns a recorded session into replayable cases through the `Redactor` (`EraseSubject` policy), preserving the tool sequence as a trajectory assertion. A production import without a redactor fails with `ErrImportRedactorRequired`.
- **Import from feedback**: `evals.FromFeedback(store stores.FeedbackStore, sessionID, name string)` reads `store.Feedback(ctx, sessionID)` and selects the entry named `name`; its redacted `Correction` becomes the expected output and `Case.Tags` records `feedback:<name>` as provenance. `evals.Online` may weight sampling by feedback (`Rate` per score value); that selection bias is declared in the report.
- **Operator turns**: `evals.IncludeOperator()` admits `types.OriginOperator` turns into an import. Without it, no operator turn becomes an expected output and the trajectory assertion ends at the last model turn before the handoff.
- **Online**: `evals.Online{Rate, Window, Judges}` is a `Done` hook that samples finished primary runs, runs judges asynchronously outside the request path, and emits `gohan.eval.score{flow, variant, judge}` and `gohan.eval.unstable`. The job run identity reaches the evidence redactor. Window rollover resets `Rates.Unknown` without releasing still-live jobs from admission limits. Lazy `Evaluate` enforces the same calibration gate as `Start`.
- Reports carry `ReleaseID`, `Variant`, dataset hash and judge fingerprint.

Metrics: `gohan.eval.score`, `gohan.eval.unstable`, `gohan.shadow.runs`, `gohan.shadow.suppressed{tool}`; all `gohan.*` metrics gain `release` and `variant` attributes.

## Requirements

### Requirement: Shadow mode

A shadow run MUST execute side-effect tools only by replaying the primary journal or returning `ShadowSuppressed`, and MUST leave primary stores and budget untouched.

#### Scenario: side effect suppressed
ID: `release.shadow-suppressed`
- WHEN a shadow run calls `create_booking` and the primary journal has no entry for that `CallKey`
- THEN no tool code executes, the model receives `ShadowSuppressed`, and `gohan.shadow.suppressed{tool="create_booking"}` increments

#### Scenario: side effect replayed
ID: `release.shadow-replayed`
- WHEN the primary journal holds a completed entry for the same `CallKey` and fingerprint
- THEN the shadow run receives that result with `Replayed: true` and no tool code executes

#### Scenario: primary stores untouched
ID: `release.shadow-isolated`
- WHEN a shadow run completes
- THEN the primary `SessionLog` version, `Journal` and `AuditLog` are unchanged and the shadow session holds the run

#### Scenario: shadow budget separate
ID: `release.shadow-budget`
- WHEN a shadow run spends cost
- THEN the primary tree's `MaxCost` accounting is unchanged and the cost carries `Feature: "<feature>/shadow"`

#### Scenario: shadow suspension terminal
ID: `release.shadow-suspension`
- WHEN a shadow run would suspend for `HumanApproval`
- THEN it finishes with `Done{Reason: ShadowSuspended}` and no checkpoint is written

### Requirement: Release identity

`Build` MUST derive `ReleaseManifest.ID()` deterministically, and every run MUST carry `ReleaseID` and `Variant` on spans, audit records, `Done` metadata and metrics.

#### Scenario: release id deterministic
ID: `release.id-deterministic`
- WHEN `Build` runs twice with identical inputs
- THEN `ReleaseManifest.ID()` is identical, and changing one prompt string changes it

#### Scenario: run carries release and variant
ID: `release.run-attributes`
- WHEN a run executes under rollout flag `assist_v2 = "b"`
- THEN spans, audit records, `Done` metadata and metrics carry `release=<id>` and `variant="b"`

### Requirement: Evals

The suite MUST fail on an unpinned dataset, and gate results MUST follow the delta bands with judge medians and shadow reports. `Import(ctx, h stores.History, opts ...ImportOption) ([]Case, error)` runs history through the `Redactor`. `FromFeedback(store stores.FeedbackStore, sessionID, name string)` reads `store.Feedback(ctx, sessionID)` by name. `IncludeOperator()` includes `types.OriginOperator`. Provenance rides `Case.Tags`. `gohan.eval.score` carries labels `flow`, `variant` and `judge`.

#### Scenario: dataset pinned
ID: `release.dataset-pinned`
- WHEN a dataset file changes but its recorded hash does not
- THEN the suite fails before any case runs

#### Scenario: delta gate bands
ID: `release.delta-gate`
- WHEN baseline is 0.90 and candidates score 0.84, 0.87 and 0.89
- THEN the results are Fail, NeedsReview and Pass respectively

#### Scenario: judge median and spread
ID: `release.judge-median`
- WHEN a judge returns 0.6, 0.9 and 0.85 for one case
- THEN the case score is 0.85 and it is flagged `Unstable`

#### Scenario: pairwise shadow report
ID: `release.pairwise-report`
- WHEN `evals.Shadow` runs 50 recorded inputs
- THEN the report has 50 rows each with score delta, tool-sequence diff, cost and latency for both flows

#### Scenario: import skips operator turns
ID: `release.import-skips-operator-turns`
- WHEN a session with operator turns is imported without `IncludeOperator()`
- THEN no operator turn becomes an expected output and the trajectory assertion ends at the last model turn before the handoff

#### Scenario: import redacts
ID: `release.import-redacted`
- WHEN a production session containing a phone number is imported
- THEN the case holds the pseudonymised value and the original tool sequence

#### Scenario: import from feedback
ID: `release.import-from-feedback`
- WHEN a session has `thumbs: false` on `m3` with a correction
- THEN `Import` with `FromFeedback(store, sessionID, "thumbs")` yields one case whose expected output is the redacted correction, whose provenance names the score, and whose `Tags` carry `feedback:thumbs`

#### Scenario: online sampling off the request path
ID: `release.online-sampling`
- WHEN `evals.Online{Rate: 0.1}` is installed and 1 000 runs finish
- THEN about 100 are judged, no `Done` is delayed by a judge call, and `gohan.eval.score` carries `flow`, `variant` and `judge`

### Requirement: Online evaluation is bounded
Evaluation MUST NOT delay primary completion. Queue, worker, deadline and budget limits MUST be explicit and enforced.

Shutdown MUST return within its context, and settlement and record export during shutdown MUST run under that context, never a background context. Bounded return does not require a cooperating sink; unacknowledged records are reported unresolved, never delivered, and are not retried after shutdown. Unfinished work settles exactly once per the closure policy.

#### Scenario: Judges exceed capacity
ID: `release.online-bounded`
- **WHEN** judges block while primary completions exceed evaluation capacity
- **THEN** primary completion remains available and excess work is skipped without exceeding worker limits

#### Scenario: Shutdown is bounded by its context
ID: `release.online-shutdown-bounded`
- **WHEN** an `Ingest` call is already blocked when shutdown starts with a deadline shorter than the sink's block
- **THEN** the blocked export observes the shutdown context's cancellation at the deadline
- **AND** shutdown returns at the deadline whether or not the sink cooperates
- **AND** records the sink did not acknowledge are reported unresolved, never as delivered, and no export is retried on a background context after shutdown

#### Scenario: Closure policy disposes unfinished and unacknowledged work
ID: `release.online-shutdown-closure-dispositions`
- **WHEN** shutdown drains a queued job, a job whose judges are unfinished, and a completed judgment whose export the sink never acknowledged, under each closure policy
- **THEN** `CloseUnscored` settles each unfinished job exactly once as unscored with category `timeout` and attempts one export record for it
- **AND** `CloseSkipped` counts each unfinished job exactly once as skipped and exports no record for it
- **AND** the completed judgment is accounted exactly once as evaluated and its unacknowledged export is reported unresolved, not exported again and not counted as delivered

### Requirement: Unscored evaluation cannot pass
Missing evidence, absent references and evaluator failures MUST produce explicit unscored outcomes. Required gates MUST NOT treat them as success.

#### Scenario: Evidence is unavailable
ID: `release.online-unscored`
- **WHEN** faithfulness has no claims, recall lacks references or a judge times out
- **THEN** each result is unscored with a reason and cannot pass a required gate

### Requirement: Evaluation provenance is durable

Results MUST retain evaluator versions, evidence references, sampling probability and release identity. Retried exports MUST preserve evaluation IDs. Evaluation export MUST use the shipped `types.RecordSink` and `types.SignalEval` records. The Langfuse adapter MUST translate `ExportRecord.Eval` to its ingestion API without introducing a new sink or record shape. A destination that does not admit `SignalEval` MUST fail with `types.ErrExportUnsupportedSignal`.

#### Scenario: Result export resumes
ID: `release.online-provenance`
- WHEN a sampled result is exported after an outage and restart
- THEN its identity, provenance and independent scores survive without identity metric labels

### Requirement: Judge calibration is explicit
Activation MUST require configured criteria and versioned human labels. Model or rubric changes MUST invalidate prior calibration approval.

#### Scenario: Judge version changes
ID: `release.online-calibration`
- **WHEN** the judge model changes after calibration
- **THEN** activation is refused until the configured calibration gate passes for that version

### Requirement: Shadow-run orchestration serves no caller

Shadow-run orchestration MUST replay recorded traffic or run a scripted suite against the release candidate with the candidate in the frozen `Shadow` run mode, and MUST refuse to install any caller transport on the candidate run.

#### Scenario: recorded traffic replayed
ID: `release.shadow-traffic-replay`
- WHEN the orchestrator replays a cassette of recorded inputs against the candidate build
- THEN the challenger runs in `Shadow` mode, every input yields a pairwise row and no caller transport exists on the run

#### Scenario: scripted suite accepted
ID: `release.shadow-scripted-suite`
- WHEN the orchestrator runs a scripted suite instead of a cassette
- THEN each scripted case yields a pairwise row with score delta, tool-sequence diff, cost and latency

#### Scenario: candidate cannot serve
ID: `release.shadow-no-caller-serving`
- WHEN the orchestrator is asked to attach a caller transport to the candidate run
- THEN the request fails before any run starts and no caller receives a response

### Requirement: Release checks are manifest-driven

The checks that gate a release MUST be enumerated from the `ReleaseManifest` computed by `Build` and MUST consume the manifest entries plus declared dependency and compatibility evidence.

#### Scenario: checks enumerated from manifest
ID: `release.check-manifest-driven`
- WHEN the release check suite runs
- THEN every check name names a `ReleaseManifest` entry and a check exists for each declared surface

#### Scenario: dependency evidence required
ID: `release.check-dependency-evidence`
- WHEN a declared dependency has no pinned-version evidence record
- THEN its check fails naming the dependency and the missing evidence

#### Scenario: compatibility evidence required
ID: `release.check-compat-evidence`
- WHEN a declared surface has no compatibility policy record for the release
- THEN its check fails naming the surface and the missing record

#### Scenario: checks fail closed
ID: `release.check-fail-closed`
- WHEN any check fails, is unscored or cannot run
- THEN the suite denies the release and names every failing check

### Requirement: The release decision is durable

The check suite MUST emit one durable decision record carrying the check results with reasons, the shadow report reference, dataset hashes, judge fingerprints, `ReleaseID` and `Variant`, and re-emitting it MUST preserve the decision identity.

#### Scenario: decision survives replay
ID: `release.decision-durable`
- WHEN the decision record is re-emitted after a restart
- THEN its identity, check results, evidence references and release attributes are unchanged

### Requirement: Independent adapter verification

Independent verification MUST check each eligible adapter against its published root pin in `expectedRoots`. Use isolated copies with `GOWORK=off`. Reject manifest replacements and check availability, checksums, compilation, tidy cleanliness and conformance. Keep examples on their workspace acceptance wrapper. Verification MUST leave tags and publications unchanged.

#### Scenario: Workspace success cannot mask standalone failure
ID: `release.adapter-isolation-required`
- **WHEN** a manifest contains a replacement or the adapter compiles only in the workspace
- **THEN** isolated verification refuses qualification without tagging or publishing

### Requirement: Release API compatibility verification policy

API comparison MUST load separate baseline and candidate type graphs under the same build configuration. It MUST preserve v0/v1 reporting and allow documented keyed-struct additions. An unrelated load failure MUST fail comparison. The release contract MUST declare `ShadowSuppressed` in a normative Go block.

#### Scenario: Release compatibility policy matches current multi-module pins
ID: `release.api-check-policy-current`
- **WHEN** the comparison checks public types in files selected for the target build
- **THEN** it reports incompatible generic methods, constraints, variadic parameters, inferred variable types and imported identities. Permitted keyed additions pass

### Requirement: Historical baseline correction remains narrowly bounded

Only a temporary comparison copy of `adapter/otel/v0.1.0` may change after verification that its release commit matches root `v0.1.0`. Report the original and corrected pins. Replace only the `v0.0.0` root requirement and its workspace replacement with published `v0.1.0`. Independent adapter verification MUST use the published manifest unchanged.

#### Scenario: Historical baseline exception stays bounded
ID: `release.historical-baseline-bounded`
- **WHEN** `just api-check` inspects a different baseline, a mismatched release commit or an unrelated load failure
- **THEN** no manifest rewrite exception is applied and unresolved loads fail comparison
- **WHEN** the verified historical pair needs the approved correction
- **THEN** the report identifies the correction and every unrelated dependency stays unchanged

### Requirement: Judge error usage is charged before retry

Usage reported on a terminal error chunk MUST be charged to the judge job and online ledger before a retry is issued.

#### Scenario: judge error usage charged
ID: `release.judge-error-usage-charged`
- **WHEN** a judge attempt reports token usage on a terminal error chunk and a retry runs
- **THEN** the reported usage and its ledger cost are charged exactly once and the retry result is accounted separately

### Requirement: Judge usage uses ledger pricing

Judge cost SHALL follow the run ledger's usage pricing rule. Judge retries SHALL retain their immediate retry timing.

#### Scenario: Judge usage uses ledger pricing
ID: `release.judge-cost-matches-ledger`
- WHEN a judge reports usage including token, cache-write, sandbox or provider-tool usage
- THEN its cost equals the ledger cost for the same usage and pricing

### Requirement: Judge score parsing ignores list numbering

Judge output parsing MUST read the score the rubric requests on its inclusive 0..1 scale. The score is a standalone decimal in `[0,1]`; enumeration prefixes and list numbering such as `1.` and `2)` are never scores. A stated `0` is a scored result; output with no score token is an unscored `judge_failed` result with a reason, never a zero score. Unscored results MUST NOT pass a required gate or calibration agreement.

#### Scenario: list numbering is not a score
ID: `release.judge-score-ignores-list-numbering`
- **WHEN** the judge output opens with numbered list markers and states its score later
- **THEN** online judging and calibration both return the stated score
- **AND** a reply with several in-scale numbers returns the labelled score, or the last in-scale number when unlabelled
- **AND** bare `0` and `1` are accepted as scores

#### Scenario: zero score is valid
ID: `release.judge-score-zero-is-valid`
- **WHEN** a judge reply states the score `0`
- **THEN** the dimension is a scored zero on the unit scale and is not treated as unscored

#### Scenario: missing score is unscored
ID: `release.judge-score-missing-is-unscored`
- **WHEN** the judge output carries no score token
- **THEN** online judging returns an unscored `judge_failed` result with a reason instead of a zero score
- **AND** the result cannot pass a required gate and fails calibration agreement

### Requirement: Typed case fields

`Case` SHALL accept structured data: `input` and `expected` decode a JSON string into the string fields, JSON `null` into empty strings, and any other JSON value into `InputRaw` and `ExpectedRaw`; an omitted key leaves both fields zero. `Meta` carries metadata the runner ignores; callers that receive the `Case` read it. When a raw field is non-empty it takes precedence over the string field in every case-loading and evaluation rule.

#### Scenario: structured input decodes beside the string form
ID: `release.case-structured-fields`
- **WHEN** either loader reads cases where `input` and `expected` hold, across records, an object, a number, an array, an empty string, JSON `null`, or are omitted, and one record carries `"meta": {"source": "prod"}`
- **THEN** a JSON string or `null` decodes into the string field as today, a non-string value decodes into the raw field, and an omitted key leaves both fields zero
- **AND** the object case decodes into `InputRaw` with `Meta` filled, while `"input": "book a flight"` decodes into `Input` with `InputRaw` empty
- **AND** the array loader and `LoadCasesJSONL` produce identical `Case` values for the same records
- **AND** a case with a string input and a structured expected keeps its string input

#### Scenario: raw fields win on a hand-built case
ID: `release.case-field-precedence`
- **WHEN** a caller builds a case with both `Input` and `InputRaw` set, and both `Expected` and `ExpectedRaw`, with an empty `ID`
- **THEN** the raw fields rule the case everywhere: it drives `CaseFlow`, the hash covers the compacted raw values, the fallback ID derives from the compacted `InputRaw`, and `Row.Input` records the compacted `InputRaw`

### Requirement: Typed shadow seam

`Side` MAY hold `CaseFlow` (`evals.ShadowCaseFlow`) beside `Flow`. Selection keys on the effective input alone: a case whose `InputRaw` is set SHALL drive `CaseFlow`; a case whose effective input is the string field SHALL keep driving `ShadowFlow` even when `ExpectedRaw` is set. Before any case runs, a suite that needs a seam a side does not provide SHALL fail with `ErrShadowConfig`.

```go
var ErrShadowConfig = errors.New("gohan/evals: shadow configuration invalid")
```

#### Scenario: structured case drives the typed flow
ID: `release.case-text-flow`
- **WHEN** a side sets `CaseFlow` and the dataset holds one structured case and one text-only case
- **THEN** the structured case drives `CaseFlow` with the decoded `Case` and the text-only case drives `Flow` with its string input
- **AND** a structured case against a side without `CaseFlow` fails with `ErrShadowConfig` before any case executes
- **AND** a text-only case against a side with only `CaseFlow` set fails with `ErrShadowConfig` before any case executes

### Requirement: Dataset hash stability

Both loaders SHALL feed one dataset hash and pin check. The hash is SHA-256 over canonical case bytes: `ID`, the effective input and expected (string value or compacted raw JSON), and `Tags`; `Meta` never enters it, so datasets that carried ignored `meta` keys keep their recorded pins. A `Case` SHALL marshal back to those bytes, a raw field re-emitting under its original key, so decoding and encoding never move the hash.

#### Scenario: one hash across formats and round trips
ID: `release.case-hash-stable`
- **WHEN** the same ordered cases load from an array and from independently written JSONL fixtures, and a structured case is decoded and then re-encoded
- **THEN** both formats hash identically and accept one pin, and the round trip re-emits each raw field under its original key byte-for-byte
- **AND** changing the effective input, the effective expected, or `Tags` breaks the pin before any side executes, while changing only `Meta` keeps it

### Requirement: Unhashable case refusal

A case whose canonical bytes cannot be produced SHALL be refused before any case executes: a raw field that is not valid JSON fails decoding at load time and fails the run's hash for a case built in code. The refusal is an error naming the case, never a hash substituted over empty bytes. `Meta` cannot make a case unhashable because it stays outside the hash.

#### Scenario: invalid raw JSON refused before any run
ID: `release.case-unhashable-refused`
- **WHEN** a dataset line carries `"input": {"a":}` that is not valid JSON, or a caller builds a case whose `InputRaw` bytes are not valid JSON with a valid pin
- **THEN** the loader fails the decode with path and line, and the built case fails the run before any case executes with an error naming it
- **AND** no hash over empty bytes is substituted for the uncomputable one

### Requirement: JSONL case loading

`LoadCases` SHALL keep its JSON array behavior. `LoadCasesJSONL` SHALL stream one case per non-empty line through a bounded scan that holds one line at a time with no line-length cap, and fail the first bad line with `CaseLineError{Path, Line, Err}`, `Line` the 1-based physical line counting blank lines.

```go
type CaseLineError struct {
	Path string
	Line int
	Err  error
}
```

Both formats SHALL share the dataset hash and pin check.

#### Scenario: array loading unchanged
ID: `release.cases-array-unbroken`
- **WHEN** `LoadCases` reads a JSON array of cases with string inputs
- **THEN** every case decodes with its string `Input`, `Expected` and `Tags`, and the run's dataset hash matches the hash recorded before structured fields existed

#### Scenario: JSONL loads one case per line
ID: `release.cases-jsonl-lines`
- **WHEN** `LoadCasesJSONL` reads a 10 000 line export with blank lines interleaved and one line holding a case far larger than any fixed scan-buffer cap
- **THEN** it returns one case per non-empty line, reading the file as a stream that holds one line at a time with no line-length cap
- **AND** loading the same ordered cases from an array produces the same dataset hash and accepts the same pin
- **AND** changing a structured input with the original pin causes both formats to fail the pin check before any side executes

#### Scenario: malformed line named
ID: `release.cases-jsonl-line-error`
- **WHEN** the third physical line of a JSONL file, preceded by one blank line, does not decode into a case
- **THEN** loading stops with `CaseLineError` naming the path and line 3 counted over physical lines, returning zero cases with the error and no case run
- **AND** the decode cause stays reachable by unwrapping `CaseLineError.Err`
- **AND** a file with no case lines yields zero cases, which the run refuses before any case executes

### Requirement: Online evaluation redaction identity, window rollover, and calibration bounds

`Online` workers MUST attach `RunInfo` to each job context before redacting evidence, track live in-flight jobs separately from per-window `Rates.Unknown` so window rollover cannot drive `Unknown` negative, count synchronous `Ingest` errors as unresolved, and enforce the calibration policy documented in ADR-0255. `calibration` MUST accept exact `mae == MaxClassError` (including `0.0`) and reject `NaN`. `Gate.Decide` MUST fail closed on `NaN`.

#### Scenario: Online worker redacts with shipped Redactor
ID: `release.online-eval-redaction-identity`
- **WHEN** `Online` runs an evaluation job wired with `std/redact.Redactor`
- **THEN** evidence redaction receives `RunInfo` and succeeds without `ErrMissingIdentity`

#### Scenario: Window rollover keeps Unknown non-negative
ID: `release.online-window-roll-unknown-safe`
- **WHEN** an online evaluation window rolls while prior-window jobs remain in flight and later complete
- **THEN** `Rates().Unknown` never becomes negative and budget overshoot protection stays active

#### Scenario: Calibration accepts exact boundary and zero error
ID: `release.calibration-exact-boundary`
- **WHEN** a judge achieves `mae == MaxClassError` (including `mae == 0.0` against `0.0`)
- **THEN** calibration accepts the judge while rejecting `NaN`
