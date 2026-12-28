# Chains, prompts and Explain

Capability: `chains` · Spec v1.2 (ADR-0235) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `chains` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 6.8 Middleware and chains

```go
type ModelFunc func(ctx context.Context, req ModelRequest) iter.Seq2[ModelChunk, error]
type ModelMiddleware func(next ModelFunc) ModelFunc

type EmbedFunc func(ctx context.Context, req EmbedRequest) (EmbedResponse, error)
type EmbedMiddleware func(next EmbedFunc) EmbedFunc

type TranscribeFunc func(ctx context.Context, req TranscribeRequest) (Transcript, error)
type TranscribeMiddleware func(next TranscribeFunc) TranscribeFunc
// EmbedFunc, EmbedMiddleware, TranscribeFunc, and TranscribeMiddleware are owned by core/chains; std keeps type aliases and ships the middleware constructors.

type ToolFunc func(ctx context.Context, call ToolUse) (ToolResult, error)
type ToolMiddleware func(next ToolFunc) ToolFunc

type StepKind int

const (
	KindGuard StepKind = iota
	KindGate
	KindJournal
	KindLimit
	KindRetry
	KindFallback
	KindHedge
	KindTelemetry
	KindRedact
	KindCache
	KindUser
	KindHooks
	KindRouter
	KindBudget
)

type Step[M any] struct {
	Name     string
	Kind     StepKind
	Applies  func(ToolSpec) bool
	Use      M
}

type ToolChain []Step[ToolMiddleware]
type ModelChain []Step[ModelMiddleware]

type StepError struct {
	Step string
	Err  error
}
```

Core defines chains as **data** and validates ordering constraints (declared per `StepKind`, e.g. `Journal` must be inside `Gate`; `Retry` must be inside `Fallback`; `Hedge` must be outside `Fallback` and inside `Router`; `Budget` must be outside `Hooks`). Core ships **no steps**. The definition's `ModelChain` and `ToolChain` fields carry chains explicitly; a flow built with empty chains calls the raw model and tools. Every step is named; a panic or error inside a step is wrapped as `StepError{Step}` so stack traces and logs name the step. `Applies` lets a step skip tools by spec (used by `std` to exempt `ReadOnly` tools from journaling and shielding).

**Hedging.** `std/hedge.New(HedgePolicy{After, Targets, Budget, MaxExtra})` is a `KindHedge` step. When the primary attempt has produced no body chunk within `After` (default: the endpoint's rolling P90 time-to-first-chunk from `std/telemetry`, never below 800 ms; a fixed `time.Duration` may be given), it starts at most `MaxExtra` (default 1) further attempts on the router's next targets — never the same endpoint — and the first attempt to deliver a body chunk wins; the others are cancelled through their ctx. `Budget` (default 0.05) is a token bucket of hedges per base call; when empty no hedge fires and `gohan.hedge.budget_exhausted` increments. A hedge is refused when the target's breaker is open or half-open, when the call declares provider-executed tools (`tools`), when `Caps.Streaming` is false, or when the profile's `LatencyClass` is `Batch`. The losing attempt's `Usage` is added to the run's usage and cost as `gohan.usage.hedge_loser`, counted against `RunLimits.MaxCost` and quota pools; the journal records one model step with `Attempts` and the winner's endpoint; `Usage.ModelVersion` is the winner's; cassettes record and replay the winner only. `Retry` applies per attempt, `Fallback` when every attempt fails, and shutdown, cancellation and `ConsumerStall` cancel all attempts. Metrics: `gohan.hedge.fired{target}`, `gohan.hedge.won{target}`, `gohan.hedge.budget_exhausted`, `gohan.hedge.refused{reason,class}` (where `target` is the bounded profile or endpoint key per ADR-0252).

`gohan/std` provides the recommended chains as short exported functions. `std.ToolChain(opts)` and `std.ModelChain(opts)` return the orders below; `std.Interactive()`, `std.Agentic()`, `std.Batch()` bundle chains, prompts, guards and limits for a latency class. They are meant to be read and, when needed, copied into a service and edited. User middleware goes into the named slots or anywhere ordering validation allows.

```
Tool:
  telemetry
  → resolve + validate     unknown name → Failed result + gohan.tool.unknown; args vs Schema → Failed(Permanent)
  → limits                 RunLimits.MaxToolCalls
  → [user: outer]          kind: User
  → scope check            RequiredScopes vs Principal; hard Deny
  → permission gate        Decider + Effect defaults; Ask → suspend
  → hooks                  BeforeTool / AfterTool / OnToolError, loop detector
  → journal + idem key     Applies: Effect != ReadOnly. Reserve by CallKey and Fingerprint / replay / pin key / Complete
  → [user: inner]
  → tool-result guard      indirect injection, secrets, PII
  → output store           content > MaxOutput → Ref + truncated inline
  → cancel shield          Applies: Effect == SideEffect. context.WithoutCancel + tool timeout; result persisted before cancellation is honoured
  → timeout                SideEffect timeout → Outcome: Unknown
  → tool

Model:
  telemetry                incl. TTFT, TPOT, usage, cost
  → limits                 RunLimits counters stop at StopLimit; MaxCost / MaxWallClock abort
  → [user: outer]          kind: User; CacheStep kind only under the cache contract (§6.8b)
  → budget                 per tenant / flow / run; charged on reported usage
  → hooks                  BeforeModel / AfterModel / OnModelError
  → router                 selects endpoint(s) among validated profiles
  → hedge                  optional; one extra attempt on the next target when the primary's first body chunk is late (std/hedge)
  → fallback               class-based, across endpoints, only before first chunk; re-fits context per target
      per endpoint:
      → breaker            circuit breaker per endpoint (opens on error-rate / consecutive RateLimited+Transient)
      → limiter            rate + in-flight bulkhead (MaxInFlight)
      → retry              class-based, only before first chunk; waits `ModelError.RetryAfter` when a retried class carries one (`ClassRateLimited` is not retried by default)
      → [user: inner]     kind: User
      → provider
```

Model error classes and default policy (`errors.go`):

| `ModelError.Class` | Retry (same endpoint) | Fallback (next endpoint) | Surface |
|---|---|---|---|
| `ClassRateLimited` | never (except opt-in HTTP 429 retry) | immediately | if all endpoints exhausted |
| `ClassTransient` (5xx, `Connect`/`FirstChunk` timeouts, connection) | yes, bounded, backoff | after retries | if exhausted; an `Idle` expiry after the first chunk is `Permanent` for that call (`model`) |
| `ClassContextOverflow` | once, after `ContextPolicy` (projections, then compaction) against the same profile | yes, re-fit against target | if still overflowing |
| `ClassContentPolicy` | never | never | always, as the `gohan.content_policy` problem from `ModelError{Class: ClassContentPolicy}` |
| `ClassDeprecated` | never | to `Successor` only | if no successor; never as a fallback message |
| `ClassAuth`, `ClassPermanent` | never | never | always |
| `ClassVersionDrift` (`Caps.StrictVersion`) | never | immediately | if every endpoint drifted |

Providers normalize their errors into these classes; the conformance suite checks the mapping with recorded fixtures. Breaker state and every failover decision are recorded as span events and `gohan.model.failover` metrics.

Hook outcomes (sugar over middleware):

| Outcome | Model hooks | Tool hooks |
|---|---|---|
| `Continue` | proceed | proceed |
| `Replace(x)` | use message `x` | use result `x` |
| `Deny(reason)` | – | not executed; model sees error result |
| `Suspend(reason, payload)` | suspend run | suspend run |
| `Abort(err)` | stop, not resumable | stop, not resumable |

Hooks run in registration order; first non-`Continue` wins. The loop detector (built-in hook) aborts or denies when the same tool with identical args is called more than N times in a run.

### 6.8a Prompts and Explain

```go
// (illustrative) names may change during M0; see contract tiers
type PromptSet struct {
	FenceOpen, FenceClose string
	DataNotInstructions   string
	OutcomeUnknown        string
	ReadBackHint          string
	OutputRefHint         string
	RepairInstruction     string
	NotesPreamble         string
	OperatorTurn          string
	Version               string
}

// (illustrative) built by Build; holds resolved flows, chains, profiles and the ReleaseManifest
type Stack struct{}

type Explanation struct {
	Flow     string
	Profile  string
	Steps    []StepInfo
	Prompts  map[string]string
	Skills   map[string]string
	Release  string
}

type StepInfo struct {
	Name    string
	Kind    StepKind
	Applies []string
}

func (s *Stack) Explain(f any) Explanation
```

Core has no default `PromptSet`; `std.DefaultPrompts` is an exported value. `Build` requires a `PromptSet` whenever any step or provider uses one (validated at startup, named per consumer), and the manifest records its hash and `Version`. No other string authored by gohan ever reaches a model.

`Explain` returns the resolved tool and model chains with `Applies` outcomes for each registered tool, profile and fallback resolution, strategies, guards, limits and expected persistence writes per turn. It renders a sample from the resolved profile, instructions, tools and sample history through the flow's explicit safe preview. A supported sample contains every applicable `PromptSet` string with its origin marked and matches execution preparation for the same pure input. Without a safe preview, `Explain` reports the sample unavailable instead of invoking an arbitrary assembler. A supported preview performs no provider, upload, store or budget operation and represents unresolved blobs deterministically. `std.ExplainHandler` serves the explanation over HTTP on a debug port. A service may also expose it as its own `explain` subcommand, with JSON when stdout is not a TTY.


## Requirements

### Requirement: Opt-in retry of HTTP 429 responses

The standard retry middleware SHALL expose `retry.WithHTTP429Retry()` to retry a `ClassRateLimited` failure with HTTP status 429 on the same endpoint. The option MUST honor the configured retry count and delay and MUST stop retry after a chunk is emitted. Other failures MUST follow the default class table.

#### Scenario: configured HTTP 429 retry preserves other retry decisions
ID: `chains.http-429-retry-opt-in`
- **WHEN** a caller enables same-endpoint retry for HTTP 429
- **THEN** a qualifying failure before the first chunk may retry within policy
- **AND** default behavior, other HTTP statuses, non-rate-limited errors, and errors after a chunk follow the existing decisions


### Requirement: Canonical chain

`conformance.Chain` SHALL assert ordering on every backend.

#### Scenario: denied call not journaled
ID: `chains.denied-call-not-journaled`
- WHEN the gate denies a `SideEffect` call
- THEN no journal entry exists for its `CallKey`

#### Scenario: scope before decider
ID: `chains.scope-before-decider`
- WHEN the principal lacks `booking:write` and the decider would return Allow
- THEN the call is denied and the decider is not invoked

#### Scenario: fallback charged
ID: `chains.fallback-charged`
- WHEN the primary endpoint fails before the first chunk and the fallback succeeds
- THEN the budget is charged with the fallback's usage

#### Scenario: no retry after first chunk
ID: `chains.no-retry-after-first-chunk`
- WHEN a provider fails after emitting a delta
- THEN the error surfaces; no retry and no fallback occur

#### Scenario: cache replace is free
ID: `chains.cache-replace-is-free`
- WHEN an outer-slot cache middleware returns `Replace`
- THEN no usage is charged and no provider call occurs

#### Scenario: per-endpoint limits
ID: `chains.per-endpoint-limits`
- WHEN endpoint A is at `MaxInFlight`
- THEN calls routed to endpoint B are not delayed by A's limiter

### Requirement: Side-effect-free Explain sample

`Explain` SHALL use resolved profile, instructions, tool specs and sample history with the same prompt insertion and pure transforms as execution. Preview SHALL NOT call providers, uploads, stores or budgets. It SHALL represent unresolved blobs deterministically without loading them. Invoke user assembly only through an explicit safe preview contract. Without one, report the sample unavailable, not empty or successful.

#### Scenario: preview matches pure execution preparation
ID: `chains.preview-pure-match`
- **WHEN** a flow supplies a safe preview and execution receives the same pure assembly input
- **THEN** the sample matches the prepared execution request and retains prompt origins

#### Scenario: blob preview has no effects
ID: `chains.preview-blob-no-effects`
- **WHEN** resolved instructions contain a blob reference and `Explain` renders a supported preview
- **THEN** the sample represents the reference and no uploader, provider, store, or budget operation occurs

#### Scenario: effectful assembler has no preview contract
ID: `chains.preview-unavailable`
- **WHEN** a flow supplies an execution assembler without an explicit safe preview
- **THEN** `Explain` reports the sample unavailable and does not invoke that assembler

### Requirement: No hidden behavior

`std/hedge.New(HedgePolicy{After, Targets, Budget, MaxExtra})` MUST be a
`KindHedge` step placed inside `Router` and outside `Fallback`.

#### Scenario: empty chains
ID: `chains.empty-chains`
- WHEN a flow is built with core only, no `std`, and empty chains
- THEN a run calls the raw model and tools with no added prompt text, no guards, no journal; `Explain` shows zero steps and the assembled request equals instruction + history + input

#### Scenario: prompt strings accounted for
ID: `chains.prompt-strings-accounted-for`
- WHEN `Explain` renders the assembled request for a `std.Interactive()` flow
- THEN every non-user, non-instruction string in it maps to a named `PromptSet` field, and the manifest carries the `PromptSet` hash

#### Scenario: step-named failure
ID: `chains.step-named-failure`
- WHEN a user middleware panics inside the tool chain
- THEN the flow returns `*StepError{Step: "<name>"}` wrapping the panic, and the span records the step

#### Scenario: read-only tools pay nothing
ID: `chains.read-only-tools-pay-nothing`
- WHEN a turn calls only `ReadOnly` tools
- THEN no journal read or write occurs, no cancel shield is applied, and exactly one `SessionLog.Append` happens

#### Scenario: preset is copyable
ID: `chains.preset-is-copyable`
- WHEN `std.Interactive()`'s body is copied into a service and one step removed
- THEN `Build` validates the remaining order and the flow behaves identically minus that step

### Requirement: Hedge targets and endpoint rule

`Targets` MUST be
`func() []types.Model`, the router's ordered candidate supplier, read live at
admission time. The never-same-endpoint rule MUST filter by `ModelProfile.Name`,
so a candidate naming the in-flight endpoint is skipped and never preferred; a
router with a single target MUST leave the step inert and `Explain` MUST report
it so.

#### Scenario: hedge never same endpoint
ID: `chains.hedge-never-same-endpoint`
- WHEN the router has a single target
- THEN the hedge step is inert and `Explain` says so

### Requirement: Hedge admission

The step MUST decide admission — never-same-endpoint, breaker eligibility (a closed breaker only), budget, provider-tool ineligibility, `Caps.Streaming` false and `LatencyClass == Batch` — before it calls anything that consumes a half-open breaker probe, and `std/route` MUST expose a read-only eligibility view for this decision so that only the target the step commits to takes the probe.

#### Scenario: hedge fires on late first chunk
ID: `chains.hedge-fires-on-ttft`
- WHEN the primary endpoint returns headers at once but no body chunk within `After`
- THEN a second attempt starts on the next router target and the first body chunk delivered wins

### Requirement: Hedge budget

`Budget` MUST be a token bucket of hedges per base call, capped at one token, and
its effective rate MUST be resolvable per run from the run's `CostTags`; a run
whose tags resolve to zero MUST never hedge. When the bucket is empty no hedge
MUST fire and `gohan.hedge.budget_exhausted` MUST increment.

#### Scenario: hedge budget cap
ID: `chains.hedge-budget-cap`
- WHEN every call to a degraded endpoint would hedge
- THEN at most `Budget` of them do, the rest wait for the primary or its timeout, and `gohan.hedge.budget_exhausted` increments

### Requirement: Hedge refusal with provider tools

A hedge MUST be refused, and MUST record `types.ClassPermanent` on the refusal,
when the assembled request declares any tool whose `Executor` is
`types.ByProvider`; the primary MUST proceed unchanged and only the hedge is
refused.

#### Scenario: hedge refused with provider tools
ID: `chains.hedge-refused-with-provider-tools`
- WHEN the call declares a provider-executed tool
- THEN no hedge fires however late the first chunk is

### Requirement: Hedge accounting and replay

The losing attempt's `Usage` MUST be charged once through the run's ledger as
`gohan.usage.hedge_loser` against `RunLimits.MaxCost`, and the hedged pair MUST
journal as one model step carrying `Attempts` and the winner's endpoint on the
journal record. Replay MUST reproduce the winner's response and MUST NOT re-issue
the pair; the loser MUST have no journal entry of its own.

#### Scenario: hedge loser cancelled and charged
ID: `chains.hedge-loser-cancelled-and-charged`
- WHEN the hedge wins
- THEN the primary attempt's ctx is cancelled, its reported usage is added to the run as `gohan.usage.hedge_loser` and counts against `MaxCost`

#### Scenario: hedge single journal step
ID: `chains.hedge-single-journal-step`
- WHEN a hedged call completes
- THEN the journal holds one model step with `Attempts: 2` and the winner's endpoint, and replay reproduces the winner's response

### Requirement: Hedge loser usage is charged from the run ledger

The hedge SHALL charge each attempt once to the originating run at the served endpoint's price, including after fallback. The existing limit accounting path SHALL settle winner usage. The hedge SHALL cancel only the loser and settle its reported work before terminal cost is published. Cancellation SHALL preserve partial usage. Pumps SHALL terminate when the consumer stops iteration.

#### Scenario: A standard model chain charges the hedge loser
ID: `chains.hedge-loser-charged-from-run-ledger`
- WHEN an assembled standard chain hedges using endpoints with distinct nonzero prices
- THEN the correct run ledger and terminal cost include each attempt's usage once at its served endpoint's price for either winner

### Requirement: Two user slots validate

Chain validation SHALL allow both user positions defined in the chain order.

#### Scenario: Both user slots are populated
ID: `chains.two-user-slots-validate`
- WHEN a tool chain or model chain holds two `KindUser` steps in the drawn positions
- THEN validation passes

### Requirement: Model steps apply to every call

`Applies` filters tools by spec and is a tool chain concern; a model step
governs every model call. `ValidateModelChain` SHALL reject a model chain
whose step declares a non-nil `Applies` with the error
`chains: model step %q declares Applies: model steps apply to every call`,
and `Build` SHALL reject the flow through `ValidateModelChain`, so `Explain`
only sees admitted chains.

#### Scenario: model step declares applies
ID: `chains.model-step-declares-applies`
- WHEN a model chain step carries a non-nil `Applies`
- THEN `ValidateModelChain` rejects the chain and names the step in the error

### Requirement: Standard model chain composition

The standard model chain SHALL compose the canonical order: router outermost, hedge inside it, fallback innermost, and per endpoint the breaker, the limiter and the retry before the provider. Stack-level model middleware SHALL wrap the resolved flow chain from outside, and the fallback's endpoint chain SHALL compose over the chain's terminal so admission and stream supervision are never bypassed.

#### Scenario: standard chain assembles the canonical order
ID: `chains.standard-chain-canonical-order`
- **WHEN** the standard model chain is assembled with endpoint chains, by default and with a custom endpoint-chain callback
- **THEN** the order is router, hedge, fallback with per-endpoint breaker, limiter and retry, the callback composes over the chain's terminal instead of bypassing it, and outer stack middleware wraps the flow chain from outside
- **AND** without options the canonical pipeline is bound by default, and a terminal spy observing two providers reports each attempt's candidate identity in middleware order

### Requirement: One admission per provider invocation

Each provider invocation MUST hold one slot when admission is enabled. Routed and direct calls MUST share the stack's admission hook when configured. Retry and hedge invocations each acquire their own slot. A retry MUST release its slot before backoff. A deprecation successor MUST start only after the previous invocation releases its slot.

#### Scenario: retry backoff releases admission
ID: `chains.retry-backoff-releases-admission`
- **WHEN** a capped endpoint's attempt fails before its first chunk and the retry waits its backoff
- **THEN** the slot is free for the whole wait, a competing attempt on the same key can acquire it, and the retry reacquires admission before the provider is re-entered

#### Scenario: cap one admits a single holder
ID: `chains.admission-cap-one-single-slot`
- **WHEN** the limiter's cap is one and one call path runs primary, backoff and retry on the same key
- **THEN** at most one slot is held at any moment and no second admission is taken while the first is live

### Requirement: Hedge disable and run identity

The hedge policy MUST carry an explicit `Disabled` flag: when set, the step MUST forward every call unchanged; the flag is the only global disable. It is separate from the per-run refusal: a run whose `CostTags` resolve its effective rate to zero MUST NOT hedge while the policy stays enabled. Without run identity, the step MUST forward the primary unchanged and MUST NOT allocate a bucket or start an extra attempt.

#### Scenario: hedge disabled by policy
ID: `chains.hedge-disabled`
- **WHEN** the hedge policy sets `Disabled`
- **THEN** no hedge fires however late the first chunk is and the primary proceeds unchanged

#### Scenario: hedge requires run identity
ID: `chains.hedge-requires-run-identity`
- **WHEN** a call carries no run identity in its context
- **THEN** the step forwards the primary without starting an extra attempt and without allocating a budget bucket

#### Scenario: per-run zero rate refuses only that run
ID: `chains.hedge-zero-tag-refusal`
- **WHEN** a run's `CostTags` resolve its effective hedge rate to zero while the policy is not `Disabled`
- **THEN** that run never hedges, the refusal is per run, and other runs keep their resolved rate
- **WHEN** the policy's base `Budget` is zero or negative
- **THEN** both resolve to the documented default rate and neither disables nor gates hedging

### Requirement: Hedge budget default and bounded bookkeeping

A zero `Budget` MUST resolve to the documented default rate. Retired buckets MUST be evicted within a fixed cardinality bound that does not grow with the number of runs the step has seen, the spend path MUST NOT scan every known run per call, and a run returning after eviction MUST restart from a fresh bucket without growing retained state.

#### Scenario: hedge bucket bookkeeping is bounded
ID: `chains.hedge-budget-bookkeeping-bounded`
- **WHEN** two bounded loads of runs accumulate buckets faster than they hedge and idle past the retention bound, measured with a fake clock
- **THEN** retained entries stay within the same fixed bound at both loads and each spend performs work independent of the number of retired runs
- **AND** a run returning after eviction starts from a fresh bucket without growing the retained state

### Requirement: Hedge admission follows the live primary target

At timer fire, the hedge MUST check each target against the primary's live endpoint, including fallback, and the router's closed breakers. Without an eligible target, only the primary continues. After any admission wait the secondary MUST recheck for a closed breaker and MUST NOT take a half-open probe. The branches MUST NOT use the same endpoint concurrently, even after retargeting.

#### Scenario: fallback races the hedge timer
ID: `chains.hedge-skips-live-primary-endpoint`
- **WHEN** the primary falls back to a second endpoint and the hedge timer fires while that endpoint is in flight
- **THEN** the hedge does not start an attempt against the endpoint the live primary is using and forwards the primary alone when no other eligible target exists

### Requirement: Hedge attempts share the endpoint pipeline

The extra attempt a hedge starts MUST run through the same admission, stream supervision and breaker accounting as the primary attempt. A hedged call cancelled by the caller MUST surface the context error to the consumer, both attempts MUST be cancelled and drained before the call returns, and a cancellation MUST NOT end the call as a silently truncated success.

Caller cancellation takes precedence over a buffered provider error that has not been forwarded.

#### Scenario: hedge secondary enters the endpoint pipeline
ID: `chains.hedge-secondary-pipeline`
- **WHEN** the hedge timer fires on a late primary
- **THEN** the extra attempt acquires admission and stream supervision like the primary and its outcome feeds the endpoint's breaker

#### Scenario: cancelled hedge surfaces the context error
ID: `chains.hedge-cancel-surfaces-error`
- **WHEN** the caller cancels a hedged call before any attempt delivers a body chunk
- **THEN** the consumer observes the context error as the terminal result, both attempts are cancelled and drained, and both admission slots are released

#### Scenario: cancellation after winner selection
ID: `chains.hedge-cancel-after-selection`
- **WHEN** the caller cancels after the winner was selected while its stream is open, or the consumer stops iterating the winner
- **THEN** the consumer observes the context error where applicable, the loser's pump has completed, the winner's stream is cancelled and drained, and both admission slots are released

### Requirement: Hedge and failover metric names match telemetry allow-list

Every metric name and label required by `chains` for hedging and failover (`gohan.hedge.fired`, `gohan.hedge.won`, `gohan.model.failover`) MUST use only labels permitted by the `telemetry` allow-list (`profile`, `target` or bounded endpoint key), with cardinality bounds documented under ADR-0252.

#### Scenario: Hedge and failover metric labels pass telemetry validation
ID: `chains.metric-labels-aligned`
- **WHEN** a hedged or failed-over model call emits `gohan.hedge.fired`, `gohan.hedge.won`, or `gohan.model.failover`
- **THEN** every attached attribute key appears in the normative `telemetry` label allow-list and `std/telemetry/metrics.go`
