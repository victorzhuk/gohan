## 4. Architecture

### 4.1 Service layering

```
transport (ogen HTTP/SSE, gRPC, Kafka consumer)
   │  sets Principal, calls use case
   ▼
use case ── depends on ──▶ domain port        e.g. type Assistant interface{ Answer(ctx, Question) (Answer, error) }
                                ▲
                                │ implements (maps DTOs, maps *SuspendError → domain error)
infrastructure adapter ─────────┘
   │ holds
   ▼
gohan.Flow[In, Out] / gohan.Conversation     ◀── the only gohan type infrastructure calls
   │ implemented by
   ├─ agent flow on runtime native | eino | adkgo
   ├─ eino graph flow (compose.Runnable)
   ├─ adk-go workflow flow (sequential/parallel/loop agents)
   └─ FlowFunc (plain Go / mock)

tools ── are driving adapters: they call use cases / repositories, like HTTP handlers do
```

### 4.2 gohan internals

```
                 ┌──────────────── Flow / Conversation ────────────────┐
 Invoke/Send ──▶ │ input guard → run (backend) → structured output →   │──▶ Out / events
 Resume ───────▶ │ output guard (Buffered|Windowed) → fallback          │
                 └───────┬───────────────────────────────┬─────────────┘
                         │ backend calls governed components
            ┌────────────▼───────────┐       ┌───────────▼────────────┐
            │ Governed Model chain   │       │ Governed Tool chain    │
            │ (canonical chain     ) │       │ (canonical chain     ) │
            └────────────┬───────────┘       └───────────┬────────────┘
                         │                               │
          adapter/openai|anthropic|eino|adkgo      your tools, eino/adk tools, tool/exec
                         │
        ModelProfile · Strategies · Assembler · Limiter · Router (Decider)
                         │
     Stores: SessionLog · Checkpoints · Journal · Runs · AuditLog · EventLog    Telemetry: OTel spans + metrics
```

The canonical chain is the `chains` requirement *Canonical chain* (`openspec/specs/chains/spec.md`).

`Runs` keeps its frozen method set. The optional `CheckpointRuns` surface adds `SuspensionToken` and token-fenced `ResumingCheckpoint`; both `MemoryRuns` and PostgreSQL `Runs` implement it.

### 4.2a Core budget rule (ADR-0098)

`core` (package `gohan`, a tree — ADR-0139) contains ports, types, events, error classes and the driver (`Drive`, chain validation, the permission gate skeleton, stores contracts). Any default, matcher, heuristic, preset or policy value lives in `std`; anything protocol- or vendor-specific lives in `adapter`. A capability spec may name a core hook (e.g. `TaintHook`, `ContextPolicy`) but its implementations are `std`. Consequences applied: `SkillSource` is a `std/skills` interface; `TaintPolicy` defaults and the substring matcher are `std/taint` behind the gate's `TaintHook`; JSON-Patch diffing for `StateChanged` is `std/state`; sandbox effect derivation and secret scanning are `std/sandbox`. One exception is recorded rather than implied: the executable limit **policy** moved out of the floor into `std/limit` (`Limits`, `ToolLimits`, plus the per-endpoint `MaxInFlight` bulkhead), sequenced after per-run accounting (ADR-0148). Two further placements are deliberate exceptions to the adapter-only protocol rule: `types.ParseRetryAfter` stays in the `core/types` floor (ADR-0217) and `std/telemetry.Langfuse` stays in `std` under the telemetry spec.

> The concrete **default values** did not move with it; they are the recorded exceptions below (ADR-0220), and `core/chains` keeps the ledger and its counters. Four `Build` seeds mirror a std policy value so an un-optioned `Build` keeps the packaged behaviour; neither side of a mirror may change without the other:
>
> | Mirror (`Build` seed) | Value | std twin | Parity guard |
> |---|---|---|---|
> | `gohan.DefaultSunsetNoticeWindow` (`core/build_options.go`) | 30 d | `std.SunsetNoticeWindow` | `TestPolicyMirrorsMatchStd` (`core/defaults_parity_test.go`) |
> | `permission.DefaultControlWait` (`core/permission/gate.go`) | 5 min | `std.ControlWait` | `TestPolicyMirrorsMatchStd` |
> | `gohan.DefaultStreamBuffer` (`core/stream_buffer.go`) | 64 chunks | `std.StreamBuffer` | `TestPolicyMirrorsMatchStd` |
> | `defaultTimeouts` (`core/model_stream.go`, unexported) | Interactive 5 s / 10 s / 15 s, Agentic 10 s / 30 s / 60 s, Batch 30 s / 2 min / 5 min | `std.LatencyTimeouts` | `TestDefaultTimeoutsMirror` (`core/defaults_mirror_test.go`) and `TestPolicyMirrorsMatchStd` |
>
> `gohan.DefaultSunsetNoticeWindow` and `permission.DefaultControlWait` are exceptions in their own right: no spec prescribes their values. The other defaults `core` declares are each prescribed by a spec or recorded here as an exception:
>
> | Default | Where | Value | Witness | Prescription |
> |---|---|---|---|---|
> | `defaultMaxTurns`, `defaultMaxToolCalls`, `defaultMaxWallClock`, `defaultSoftRatio`, `defaultMaxBlobBytes` | `core/limits.go` | 20, 50, 10 min, 0.8, 256 MiB | `TestRunLimits` subtests `zero-field-from-preset`, `zero-fields-take-spec-defaults` (`core/limits_test.go`) | `limits` Contract defaults |
> | `types.InteractiveLimits`, `types.AgenticLimits`, `types.BatchLimits` (composite-literal presets; `std/presets.go` reuses them) | `core/types/limits.go` | the preset tables | `TestRunLimits` subtest `preset-installs-table` | `limits` Contract |
> | `DefaultEventLogCoalesce` (typed `EventLogCoalesce`) | `core/stream_previews.go` | 200 ms | none | `streams`, *Previews are not inputs* |
> | `stores.DefaultJournalTTL` | `core/stores/journal.go` | 24 h | none | `stores`, journal retention |
> | `stores.DefaultMemoryMaxEntries`, `stores.DefaultMemoryTTL` | `core/stores/optional.go` | 64 entries, 90 d | none | `working-state`, memory policy |
> | `stores.DefaultEventLogCapacity` | `core/stores/events.go` | 1024 events per run | none | exception: a bound of the memory store that no spec prescribes |
> | `types.DefaultMaxQueueDepth`, `types.DefaultMaxInstruments`, `types.DefaultMaxDimensionValues`, `types.DefaultMaxSeries` | `core/types/telemetry_export.go` | 2048, 256, 1024, 10000 | none | `telemetry` export-limit block |
> | `recoveredEventBound` | `core/recover.go` | 30 s | `TestRecoveryEventTail` (`core/recovery_tail_test.go`) | exception: internal recovery completion-write bound no spec prescribes |
> | `AttachStream` cross-instance poll interval | `core/conversation_stream.go` | 100 ms | none | exception: internal event-log polling interval |
> | `waitLeaseDrop` poll backoff | `core/conversation.go` | 1 ms initially, doubling to a 50 ms cap | none | exception: internal lease polling backoff |
> | `waitInflight` poll interval | `core/shutdown.go` | 1 ms | none | exception: internal shutdown polling interval |
> | `maxExactNumberDigits` | `core/types/exact_json.go` | 4096 digits | none | exception: bound on exact JSON number expansion |
> | `cheapestProfile` definition fallback | `core/definition_options.go` | lowest uncached input plus output price; ties go to the lexicographically smaller name | none | compatibility exception: implicit profile selection for definitions |
> | `permission.MinConfidence` default | `core/permission/gate.go` | `1` | none | exception: fail-closed certainty threshold not prescribed by spec |
> | `types.ClassifyProviderError` (deprecated) | `core/types/model_profile.go` | legacy provider error-code tables | none | temporary compatibility exception per ADR-0220; no shipped adapter callers, retained through its two-minor v0 deprecation window |
>
> Contract constants a spec prescribes directly (`stores.LeaseTTL`, `HeartbeatEvery`, `ReaperEvery`, `MaxPendingSignals`, `InlineBlobBytes`, `types.MaxToolArgsBytes`, the session-index page bounds) belong to their ports and are not policy defaults.

New capability specs require an approved proposal. Record candidates in the [backlog](../backlog.md). The temporary ADR-0098 freeze ended at M4 ([ADR-0244](../adr/0244-embedding-port.md)).

### 4.2b Governed native construction

A service registers its flow as a **native definition** and takes its handle from the constructor. Nothing passes a runtime or a stepper: the definition is the only thing a service writes, and the handle is what the conversation is obtained from.

The executable construction is the shipped quickstart: [`examples/quickstart/main.go`](../../examples/quickstart/main.go), function `Run`. It builds the stack from `std.Defaults()` plus `WithStores`, `WithModels`, `WithLimitBaseline` and `WithNativeAgent(gohan.NativeSpec{…})`, takes the conversation from `NewNativeConversation(stack, "quickstart", …)` and streams one `Send`. `TestQuickstartOffline` in `examples/quickstart/main_test.go` asserts that run, and `timeout 2m go -C examples run ./quickstart` runs it offline. The example is the reference for the exact option set: `Build` rejects a registered flow that has neither a named `WithLimits` entry nor an installed baseline (see *Per-run accounting*).

`WithNativeAgent(gohan.NativeSpec)` is a `Build` option, so the definition is registered before `Build` runs. `NativeSpec` carries what the flow requests at build time and what it runs: the validated `FlowRequest` (whose name is the flow name), the model `Profile` name, the `Instruction` blocks, the `Tools`, the `Assemble` function, the `chains.ModelChain` and `chains.ToolChain` to run, and the flow's own `Decider` — the tool policy the batch gate consults before any call executes. The tool list has one source: `Request.Tools` is derived from `Tools` during resolution, never supplied independently. A nil `Decider` keeps the default gate — read-only and idempotent calls pass, side effects ask, a decider error asks rather than widening permission.

`Build` resolves each registered definition once by model profile, strategies, fidelity and chain ordering. A rejected definition fails the build before any provider call. The constructor uses that resolution, and `stack.Explain(conv)` projects it with a sample assembled through the flow's explicit safe preview. Without a safe preview, Explain reports the sample unavailable rather than invoking the execution assembler. Supported previews use resolved inputs and deterministic blob references without provider, upload, store or budget operations.

#### Per-run accounting

The ledger is **per run** and reached from the run's invocation context, not from a chain or a preset. Each `Send` mints a `chains.LimitsState` and installs it with `chains.WithLimitsState`; each `Resume` mints one seeded from the spend the persisted run record already reports. Concurrent sessions share neither runtime state nor spend, and a branch under one tree shares one tree total rather than a second budget.

The executable policy lives in `std/limit`: `limit.Limits` charges model usage against the run ledger and enforces cost and wall-clock bounds, while `limit.ToolLimits` enforces tool reservations and the remaining wall clock. Without a ledger these steps forward unchanged. `Preset.Options()` also installs local per-attempt `MaxInFlight` admission, keyed by selected profile and provider credential identity, with an anonymous key when absent. Builds from the same preset or its copies share the registry. Slots last through stream termination, and `gohan.model.inflight` and `gohan.model.queue_wait` report per-profile occupancy and wait. This in-process bulkhead is separate from distributed `QuotaPool` rate limiting. `WithoutLimits()` omits the preset admission.

The standard router uses the stack's attempt admission hook when configured. Routed calls and direct recipe calls then share admission by profile and credential. Each provider invocation takes one slot, checks breaker admission after any queue wait, and releases the slot before retry backoff or a successor call. A hedge secondary can enter only a closed breaker and cannot enter an endpoint already in use by the primary of the same call. A recipe constructed with `flow.WithFlow` runs the selected flow's model chain inside the stack middleware, inherits the run's ledger and bounds or seeds a fresh ledger from the flow's resolved limits, and emits one chat span per provider attempt.

The two ceilings behave differently on purpose. Reaching `MaxTurns` or `MaxToolCalls` **stops** the run: those are budgeting counters, the step only records itself, and the run ends with `types.Done{Reason: types.StopLimit}` at its effect boundary. A cost overrun or an expired wall clock **aborts** the run: those are the hard checks, and they fire before or right after the call that crossed them. A ledger reservation exceeding `MaxToolCalls` refuses the whole batch without charging it, and the native driver returns an error matching `types.ErrBatchOverrun`. If `runtime.Batch.Run` later refuses with an error matching `types.ErrBatchOverrun`, the driver refunds the reservation and returns `*LimitExceededError{Limit: "MaxToolCalls"}`.

`MaxTotalTokens` compares the run tree's token total, independent of pricing. The limit steps warn at the soft threshold, allow equality with the cap and abort above it. A named zero never inherits this cap. `WithoutLimits()` leaves the bound visible in `Explain` but removes the preset limit steps and the automatic subflow token check. With `RunSpendRecorder`, the root saves the tree total before its suspension lease is released. Resume and recovery restore one token total across the tree and preserve each run's warning history.

**Limits resolve per flow at Build.** A `std` preset crosses its limits as `gohan.WithLimitBaseline` through `Preset.Options()`; a named `WithLimits(flow, …)` overrides that baseline regardless of option order, and a zero inheriting field takes the baseline, then the documented defaults — zero `MaxCost`, `MaxSandboxSeconds` and `ConsumerStall` stays unbounded (ADR-0207). A registered flow with neither a named entry nor a baseline fails `Build` naming the flow. `chains.WithRunLimits` carries the resolved value beside the ledger for the whole run, so the driver, the run-scoped middleware, the wall clock, the subflow budgets and `Explain` read one set. The batch scheduler runs at the tighter of the strategy cap and the resolved `MaxParallelTools`, and `Fork`/`MapReduce` admit their children through the run tree's shared gate sized by `MaxParallelChildren`; a bare recipe outside a run tree keeps its construction cap of 8.

The native driver persists the cumulative admitted tool-call total in its continuation. Resume and recovery restore that total once into the fresh ledger; already admitted pending calls use prepaid slots, while later batches consume the remaining budget.

### 4.2c Conversation lifecycle

Two properties a conversation handle owes its caller: how a run leaves, and how a client finds the run that is still going.

**Handoff is one transition, performed once.** A model-requested human handoff (`request_human`) performs a single control transition — there are no competing handoff branches that each close the run. With a session index and a control writer present, the transition persists the `HandoffContext`, sets `Control` to `ControlHandoffRequested` and audits `handoff_requested` — once. An optional store being absent skips only its own step and never the close: the run still ends with `Done{Reason: StopHandedOff}`, and the optional handoff callback fires exactly once. The persisted `HandoffContext` and the state the run returns both match the error's `HandoffContext`, so a reattached client reads the same handover it was given. Terminal reasons are preserved on the way out: a run that ends on a limit, a cancel or a handoff reports that reason in its final `Done` and in the durable run record (`FinishReasonRecorder`) instead of substituting `StopCompleted` (`flow` handoff terminal transition, `runtime` terminal stop reason preservation). `TakeOver` requires both `SessionControlWriter` and `SessionControlReader` on the session log and fails with `errControlWriterMissing` or `errControlReaderMissing` before it signals, expires or writes. PostgreSQL `SessionLog` implements both.

Takeover and lease admission share a gate on the same Stack. Takeover signals any run admitted first. Later primary admissions see `ControlHuman` before acquiring a lease, and preempted recovery leaves the checkpoint pending. Model handoff uses the optional `ConditionalSessionControlWriter` when available. With a legacy reader and writer, the Stack gate protects the read and write on that Stack only. A writer-only log cannot support takeover (ADR-0253).

**ActiveRun is owner-authorized discovery.** A client calls `ActiveRun` before `Cancel` to get the id of the session's active run. Discovery is authorized like `Cancel`: a principal of another tenant or one without session write authority receives `ErrSessionForbidden` and no run id. `ActiveRun` trusts the optional `SessionRunFinder` on `Runs`, including for runs started on another pod. The finder returns only `Running` or `Resuming` runs with a live lease, using its own clock. Without the finder, the handle checks a local run id with `ByID` when available. An inactive session returns `types.ErrRunNotActive` and no id. `ActiveRun` changes no `Send` semantics and requires no idempotency key. A detached run stays discoverable while it is `Running` or `Resuming` with a live lease.

**Lease and checkpoint ownership.** Memory and PostgreSQL `Start`, `Resuming` and `Reclaim` refuse a competing live session lease. `Reclaim` accepts only a stored `Running` or `Resuming` run with an expired lease. `ResumingCheckpoint` also requires the run's current suspension token. Where lease inspection controls progress (`Cancel`, `TakeOver`, session delete, fork, erasure and the workspace-cleanup claim), the optional `stores.SessionLeaseProbe` distinguishes an absent lease from a failed inspection; a probe error refuses the operation and never falls back to the bool-only reader.

The run mailbox accepts cancellation in `Running` and `Resuming`. Steers still require `Running`. The lease holder receives cancellation on the next drain at a safe point.

Checkpoint lifetime is store policy, independent of the run lease. The driver does not derive `ExpiresAt` from the lease. `WithMemoryCheckpointTTL` and PostgreSQL's `WithCheckpointTTL` apply a positive TTL from store time at `Put` when no explicit expiry exists; zero adds no expiry, and a negative TTL is refused before a checkpoint write.

PostgreSQL uses `clock_timestamp()` for lease, checkpoint, discovery, workspace-owner and notice-claim times. Lease and workspace-owner checks read store time after acquiring the relevant ownership locks; notice claimability is checked in the selection statement and claims are stamped after row selection. `postgres.WithClock` replaces the server clock for tests.

`ResumeReady` filters for consumed, unexpired checkpoints whose token is current on a suspended run before applying its limit. Memory discovery requires `WithMemoryCheckpointRuns`; without it, `ResumeReady` returns `types.ErrCheckpointIncompatible`. `Preempted` filters suspended runs by their stored preemption reason before applying its limit.

External `Resume` requires the checkpoints store's `CheckpointResumer` surface and the run store's optional `stores.CheckpointRuns` surface. It does not require `ResumeReadyLister`. Without a required surface, `Resume` returns `types.ErrCheckpointIncompatible` before consuming the token. Custom run stores must implement the token-fenced surface to support resume; new `Send` calls and stale-run recovery do not require it. Automatic preempted recovery skips the unsupported token-fenced path. Recovery retains the `ResumeReady` listing path. After successful consumed-checkpoint discovery, recovery skips candidates without token-fenced support. Discovery errors propagate: an unbound memory `ResumeReady` can return `types.ErrCheckpointIncompatible` before the per-candidate skip.

`Stack.Recover` handles preempted runs before stale runs. For a current `Preempted` checkpoint, it conditionally consumes the checkpoint with `ConsumeIf` before acquiring a token-fenced resume lease. It does not decide pending human approvals or other suspension reasons. A stale token cannot replace a newer suspension. Consumption is recorded separately from the resume input, so a consumed empty `Continue()` can be recovered once if the client fails before acquiring the lease. A consumed chained decision routes to the child as in live resume. Recovery selects an explicit `WithRecoveryRuntime` first, otherwise derives a native runtime for a resolved native definition; a foreign or unknown flow without an explicit runtime is abandoned as `Failed` with `Uncertain`. The selected runtime decodes and drives the run. A failed candidate does not abort the sweep: independent candidates continue and errors are returned together.

Recovered native runs restore the inherited budget from their checkpoint. Recovered primary runs use the configured consolidation and terminal evaluation. Recovery keeps the run's stored notice endpoint.

With an event log configured, recovered execution records its redacted event tail before delivery. Completion writes use a bounded context independent of reaper cancellation. Another conversation sharing the log can `Attach` from its last sequence and reads through the next `Done`, `Suspended` or `TerminalError` boundary. A failed terminal store write surfaces an error instead of delivering `Done`.

**Sub-flow calls derive their budget at the boundary.** `Stack.FlowAsTool` runs a child flow under its own tree identity and ledger branch. Depth, wall clock and cost share come from the calling run's limits and from what the parent has left; the child's spend charges the shared tree budget; the derived budget travels as `types.RunBudget` and persists in the child's suspension checkpoint, so a resumed level reuses the recorded values. A child suspension checkpoints its token in the parent's `Checkpoint.Child`, and `Resume` consumes one token per level, routes the input into the child and re-drives the parent from the settled history. Fan-out waves (`std/flow.Fork`, `MapReduce`) collect results keyed to input positions, cap their own concurrency per wave and report failures as `*PartialError` positions. An eligible synchronous native child drives that boundary run and session through a private single-use capability: the boundary keeps the lease, and the child writes only the row's metered spend and its exact terminal transition. Only recorded `LimitWarning` events with a finite ratio cross to the parent partition. They carry `ChildRunID`, `ParentRunID` and `Depth` on live attach and replay. Every other child event, including the child's `Done`, stays on the child partition (ADR-0221, ADR-0243).

The host schedules `Stack.Maintain`. It sweeps sessions under tenant retention and legal holds, then invokes any configured backend maintenance hook. A single-tenant stack can use its configured tenant. Multi-tenant hosts supply tenant discovery. PostgreSQL upkeep after the sweep keeps occupied partitions.

The optional `stores.NotesRetentionPurger` lets the sweep expire notes by their last successful write. The Working cutoff is inclusive. Zero Working retention keeps notes indefinitely. Conversation expiry preserves these notes, even after the session disappears. Held, pinned and archived sessions keep their notes. Explicit deletion still removes the owner's session notes, and subject erasure includes retained notes from expired sessions. Stores without the optional method keep their existing behavior.

Subject erasure requires the subject or `session:erase` within the target tenant. The Stack checks every configured deletion target for erasure support before removing the session. Pending erasure records stay until dependent deletions succeed. Generation-aware logs reject stale completion for reused session IDs. Legacy logs serialize erasure on one Stack, not across processes. Residency-bound stacks validate all configured regional stores at build and check effective conversation stores after overrides (ADR-0253).

For in-memory subject entries, maintenance applies the earlier of the tenant's Working deadline and the store TTL. Each tenant's purge counts list these removals under `memory`. A zero Working duration disables this sweep. Reads and writes still enforce the store TTL.

Each invocation owns its local session entry. Cleanup checks that ownership because a resume can reuse a run ID while the previous iterator unwinds. Feedback recorded after completion extends the durable event log only. A late attach at the terminal cursor returns an empty stream.

After `Shutdown` succeeds, the host can call `Stack.Close` to release stack-keyed process state. A closed stack still refuses new runs and must be rebuilt to serve traffic again.

### 4.3 Adapter roles

| Module | Roles |
|---|---|
| `core/runtime` (native) | Native runtime, agent flows |
| `adapter/openai` | Model, including vLLM and OpenAI-compatible gateways |
| `adapter/anthropic` | Model |
| `adapter/eino` | Runtime, agent and graph flows, model and tool bridges ↔ |
| `adapter/adkgo` | Runtime, agent and workflow flows, model and tool bridges ↔ |
| `adapter/mcp` | Client imports server tools; server exposes flows as MCP tools |
| `adapter/jev` | Decider |
| `adapter/otel` | Telemetry export |
| `adapter/postgres` | Session log, checkpoints, journal, runs, audit, outputs, events, notes and redaction maps; `CompleteTx` |
| `adapter/redis` | Quota-pool limiter and `EventLog` |
| `adapter/docker` | Sandbox |
| `adapter/e2b` | Sandbox |
| `adapter/agui` | AG-UI server transport over SSE and WebSocket |
| `adapter/httpapi` | REST and SSE transport generated from `api/gohan.yaml` |
| `adapter/cel` | `ExprLang` |
| `adapter/lispico` | Definition front-end and restricted `ExprLang` |
| `adapter/langfuse` | Prompt source, untrusted skill source, evaluation datasets and export |
| `adapter/openfeature` | Flags |
| `testkit/gohantest` | Scripted model, record/replay and fakes |

`↔` = import (foreign → gohan, for mixing) and export (governed gohan → foreign, for execution). `adapter/jev` now ships on disk with its live provider transport blocked: no official Jev API documentation, endpoint or client exists (§5).


## 5. Repository layout and modules

Three parts: **core** (contracts and driver code), **std** (the recommended behavior as readable code), **adapter** (everything with a third-party dependency).

```
github.com/victorzhuk/gohan                 ← module A: core + std + testkit
  go.mod                                      deps: stdlib only for shipped packages, tests use pgregory.net/rapid (ADR-0222); telemetry deps live in adapter/otel; tool schemas use the core reflection walker
  go.work                                     dev only
  core/          package gohan                driver: Build/Stack/options, Flow/FlowFunc/Conversation,
                                              Drive/DriveResume, Recover, Inspect, Explain, NewTool and type
                                              aliases for the vocabulary below. Zero default middleware,
                                              zero prompt text.
    types/       package types                value types and ports, including portable telemetry export records and lifecycle
    stores/ chains/ guards/ permission/       ports, enums and their packages
    runtime/     package runtime              Stepper, Runtime, State, Status, native runtime
                                              suspension and event vocabulary lives in types/; stream handling lives in core/
    flowdef/     package flowdef              definition model (M4); Lang/ExprLang ports
  std/           package std                  Interactive(), Agentic(), Batch() presets; ToolChain(), ModelChain();
                                              DefaultPrompts; explain HTTP handler
    permission/  guard/  structured/  route/  limit/ (local)  retry/  notes/  outputs/  tool/exec/  tool/http/  egress/  keys/  notify/
    toolsearch/  telemetry/ (GenAI, Langfuse conventions; bounded export delivery and admission policy)
    evals/       bounded online evaluation, judge calibration and provenance export
    context/ (projections, Summarize)  sandbox/ (tool set, policy)  skills/ (SkillSource, meta-tools)
    taint/ (policy, matcher)  state/ (shared state, JSON Patch)  cache/  tokens/ (Heuristic estimator)
    flow/        recipes: Extract, Classify, Route, MapReduce, Pipeline, RAG, Judge/Refine; Compile(flowdef)
    flowdef/     JSON/YAML front-end (stdlib only)
    flags/       static and env flag source, frozen-snapshot evaluation, freshness watcher
    hedge/       second model attempt beside a slow primary
    redact/      redaction rules, HMAC Redactor, KeySource, EraseSubject
    tool/provider/      provider-executed tools: the model provider runs them inside the model call
    notify/webhook/     run notices as signed Standard Webhooks POSTs
    internal/yamlmini/  restricted YAML subset parser (stdlib only)
  internal/                                   importable within the root import-path subtree
    attemptkey/            context key for a model call's served attempt record
    compat/requesthuman/   frozen legacy request_human descriptor for the deprecated core.NewRequestHumanTool
    tooldefaults/          neutral tool baseline: per-effect timeout table and inline output cap
  adapter/internal/sse                       SSE decoding for the provider adapters (root module)
  tools/                                      gate tools: Go commands and Python scripts; import no project package
    adapterverify/  apicheck/  apigencheck/  examplelint/  lintbudget/  loadgate/
    performance_gate.go  spec_legs.py  spec_coverage.py  gen_types_index.py  live_engines.py
  testkit/
    gohantest/   scripted model, record/replay, fakes, fault injection, leak checks
    conformance/ runtime, chain, flow, model suites
    storetest/   SessionLog, Checkpoints, Journal, Runs, EventLog, AuditLog suites
    sandboxtest/ sandbox conformance suite (policy, egress, timeout)
    loadtest/    fault injection over store ports and a bounded concurrent run driver
  adapter/                                    ← each directory is its OWN module with its own version
    anthropic/   Model                                                         ON DISK
    docker/      Sandbox (dev)                                                ON DISK     docker client
    eino/        runtime, graph flows, Model/Tool bridges         ON DISK     github.com/cloudwego/eino
      einoflow/      public graph helpers: eino graphs as governed flows
                     (FromRunnable, ModelNode, ToolsNode, Check)
    openai/      Model (OpenAI, vLLM, OpenAI-compatible gateways)             ON DISK
    otel/        telemetry: borrowed providers or owned export pipeline        ON DISK
    postgres/    Stores + CompleteTx                                          ON DISK  pgx, embedded SQL migrations
      cmd/gohan-postgres/   migrate and maintain commands
      internal/             history, migrate and maintain verbs, pgx transaction lint, container tests
    adkgo/       runtime, workflow flows, Model/Tool bridges      ON DISK     google.golang.org/adk/v2
      adkflow/       public graph helpers: adk-go v2 workflow graphs as governed flows
                     (FromWorkflow, ModelNode, ToolsNode, Check)
    mcp/         client + server (2026-07-28)                    ON DISK     official go-sdk
      internal/schema/    JSON Schema (2020-12) validation
    redis/       Limiter with quota pools + admission control, EventLog       ON DISK     go-redis
    jev/         Decider                                  ON DISK     blocked live transport (no official Jev API)
    langfuse/    PromptSource, SkillSource, RecordSink, datasets  ON DISK   OTLP
    openfeature/ Flags                                    ON DISK     openfeature go-sdk  M4 (`m4-openfeature-flags`)
    agui/        AG-UI server transport (SSE, WebSocket)  ON DISK
    httpapi/     REST + SSE transport generated from api/gohan.yaml  ON DISK  ogen
      gen/               ogen-generated server contracts
    cel/         ExprLang (default)                       ON DISK     cel-go
    lispico/     definition front-end, restricted ExprLang  ON DISK  go-lispico
    e2b/         Sandbox                                  ON DISK  live verification blocked
  examples/                                   ONE module consuming the adapters its examples use. Its go.mod
                                              directly requires adapter/postgres. The root resolves through go.work.
    quickstart/  excursions/  kafka-refunds/  temporal-travel/  camunda-invoice/
    data-analyst/  research-report/  support-triage/  invoice-extraction/  ops-agent/
    pr-review/  catalog-enrichment/
    testinfra/   shared Postgres test container for the full-tag example suites
  docs/
```

The map selectively lists packages across all nineteen workspace modules. It is descriptive, not an access rule: a package it does not name stays importable under Go's rules. A directory named `internal` restricts imports to the import-path subtree rooted at its parent: for example, `internal/` to the root import-path subtree, `std/internal/` to the `std/` subtree, and an adapter's `internal/` to that adapter's subtree.

All listed adapter modules exist on disk. `adapter/e2b` has a blocked live admission pending an E2B credential and network transport. `adapter/jev` has offline fixture coverage; its live transport remains blocked pending official API documentation and an endpoint. The three live-load legs require Kafka, Temporal and Camunda/Zeebe infrastructure. Provider-live example legs also carry blocked admissions pending credentials.

Release readiness is three separate facts per adapter: its `go.mod` pin, the root version required by `expectedRoots` in `tools/adapterverify/main.go`, and the verifier status. `just adapters-verify -- -list` prints the status. `eligible` means the verifier runs full conformance from an isolated copy, `pending` names the unmet qualification requirement, and `blocked` names the missing credential or transport. Eligibility alone does not prove a passing run or publication. See [compatibility](compatibility.md#versions-and-timeline) for dated release evidence.

| Adapter | `go.mod` pin | Verifier-required root | Verifier status |
|---|---|---|---|
| `adapter/adkgo` | `v0.4.6` | `v0.4.6` | eligible |
| `adapter/agui` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/anthropic` | `v0.4.6` | `v0.4.6` | eligible |
| `adapter/cel` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/docker` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/e2b` | `v0.2.0` | `v0.2.0` | blocked: needs a live E2B cloud credential (`E2B_API_KEY`) and network transport |
| `adapter/eino` | `v0.4.6` | `v0.4.6` | eligible |
| `adapter/httpapi` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/jev` | `v0.4.1` | `v0.4.1` | eligible (offline fixtures) |
| `adapter/langfuse` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/lispico` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/mcp` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/openai` | `v0.4.6` | `v0.4.6` | eligible |
| `adapter/openfeature` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/otel` | `v0.4.1` | `v0.4.1` | eligible |
| `adapter/postgres` | `v0.4.8` | `v0.4.8` | pending: hosted `TestMigrations` timed out after 10 minutes in hosted CI |
| `adapter/redis` | `v0.4.1` | `v0.4.1` | eligible |

A root release alone changes neither the adapter pin nor its verifier status. A default sweep skips pending and blocked modules and reports an incomplete result. An explicit `-mod` request for one exits nonzero.

The OpenAI row describes the checkout. The published `adapter/openai/v0.1.4` [manifest](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/openai/@v/v0.1.4.mod) also requires root `v0.4.6`.

Telemetry export keeps records, including evaluation signals, and destination, sink and optional lifecycle ports in `core/types`. `std/telemetry` owns bounded delivery and admission policy; `adapter/otel` translates SDK signals. `otel.New` borrows caller-owned providers, while `otel.NewExportPipeline` owns its providers and exposes flush and shutdown (ADR-0174). The opt-in durable local spool in `std/telemetry` owns delivery without wrapping `Pipeline` (ADR-0175). On Linux local filesystems it uses exclusive flock ownership, syncs before durable acknowledgement, delivers at least once with per-destination durable cursors, and supports crash-safe subject erasure. `adapter/otel` reaches it through `SpoolSink`, which promises bounded admission only; critical callers use explicit `Append`.

**Docker sandbox boundary.** For networked workloads, the adapter creates a labelled stopped namespace anchor from the configured trusted base image, never from a restored snapshot. The anchor has a separate root filesystem and receives `NET_ADMIN` for policy setup, address resolution and counter reads. It receives no workload files, environment secrets or snapshot contents. The adapter creates the stopped workload in the anchor's network namespace, starts the anchor and establishes the complete policy before starting any workload process.

The workload drops all capabilities, adds none and enables `no-new-privileges`. Its image entrypoint is overridden and inherited healthchecks are disabled, for fresh and restored workloads alike. Existing UID and file API semantics remain unchanged. Public `Workspace.Exec` cannot administer network policy or regain that authority. Private administration targets the anchor, never public `Workspace.Exec`, and each operation is bounded to ten seconds. Deny-all retains `NetworkMode: none` and requires no anchor.

The workload, anchor and private network carry the private labels `gohan.sandbox.role` (`workload`, `anchor` or `network`) and `gohan.sandbox.owner`, with one immutable owner name for the group. New workload `ResourceRef` values encode both identities as `gohan-workload:v1:<full-container-id>:<owner-name>`. Close and setup-failure cleanup remove the workload, anchor and private network. Cleanup errors remain visible and retryable. Helpers associated with an existing workload, running or stopped, are never reclaimed as orphans.

`Handles.Sweep` processes durable cleanup records under the existing owner and generation fence. A live lease prevents cleanup. The record retains the workload ID and immutable owner name in its original `ResourceRef`, so a fresh coordinator can retry `CloseByRef` after workload deletion without `Enumerate` or prior process state. A failed helper removal retains the record, and completion waits until the entire group is absent. Before a record exists, `Enumerate` and explicit `CloseByRef` recover unrecorded workloads and orphan helpers instead; `Sweep` does not discover them.

Snapshot publication returns the immutable image ID from `ContainerCommit`. `Enumerate` and `CloseByRef` support labelled immutable IDs and legacy labelled tags. A later publication or a failed metadata compare-and-set cannot change content behind an earlier committed reference. Legacy tags remain readable and removable without retagging or removing another snapshot.

**Egress policy boundary.** `std/egress` enforces the tool's `EgressPolicy` before any connection is opened. Under `DenyPrivate`, resolved destinations in the shared-address range `100.64.0.0/10` are refused before dialing, alongside the existing private, loopback and link-local refusals; an exact literal address listed in `Allow` (for example `100.64.9.9`) remains reachable, while other literals inside the range stay denied. When a proxy is configured, supported `http` and `https` proxy modes connect to the destination address the client already validated: the proxy receives that client-validated IP instead of re-resolving the hostname through its own DNS. The HTTP `Host` header, the TLS server name, proxy credentials, cross-host redirect validation, per-response deadlines and the exact-once release behavior of the response lifetime are preserved through the proxied path. Unsupported proxy modes fail before dispatch with `ErrEgressProxyUnsupported`. This checked-address proxy routing supersedes the archived proxy-side-DNS acceptance in `openspec/changes/archive/2026-10-06-m1-egress-policy/design.md`; the correction is approved in `docs/adr/0170-governed-call-authority-and-runtime-repair-baseline.md`, section 5.

Release rules for the multi-module repository:

- Tags: `vX.Y.Z` for the root module and `adapter/<name>/vX.Y.Z` for each adapter. Examples are a development workspace consumer, not a release module.
- The latest published root is [`v0.4.8`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.8). Each adapter has its own release. See the [publication history](compatibility.md#versions-and-timeline).
- `just adapters-verify` checks published dependencies, builds and requires passing conformance events from isolated copies with `GOWORK=off`. CI's `release-verify` job provisions Docker fixtures for the sandbox and store conformance. The recipe creates no tag or publication. Workspace replacements cannot satisfy it.
- `just examples-test` checks examples in the development workspace, separately from release verification.
- Promotion to a separate repository (ADR-0069) is a `git subtree split` plus an import-path change; nothing in core references adapter paths.

Rules:

1. An adapter may import third-party dependencies in production. Core and std production code use only the standard library and packages from the root module. Root-module tests may use dependencies approved for test use, such as `pgregory.net/rapid` (ADR-0222).
2. Core and std are one module and version together: a std preset can never compile against the wrong core, and the ordering constraints std relies on ship in the same release. M2 froze the documented port method sets. Root `v0.x` releases still list their other breaking changes under *Breaking*.
3. Adapters are separate modules: bumping, pinning or archiving one never touches core or other adapters. No gohan feature may depend on a capability only one adapter has; S1–S3 must pass on core + std + provider adapters alone.
4. Directory `core/`, package clause `package gohan`: explicit folder, idiomatic call sites (`gohan.Flow`, `gohan.Build`).
5. Services should import adapters only from their infrastructure/wiring packages; the repository does not enforce this guidance. The examples lint leg enforces a narrower boundary: an example imports neither root-module internal packages nor another example's packages. Its own subpackages and `examples/testinfra` remain allowed.
6. `Explain` is a library call. There is no external CLI: a service exposes it as its own `explain` subcommand and/or mounts `std.ExplainHandler` on a debug port.

Tooling: Go 1.27.4 (`go 1.27.4` in every workspace `go.mod`; shipped root-module packages use the standard library only, see `docs/design/go-baseline.md`), `go.work`, `just` 1.60.0 with recipes in the `justfile`, golangci-lint and govulncheck via `just security-scan`, which scans every workspace module reported by `go list -m`, testcontainers, `-race` everywhere. Depguard encodes the package boundaries of §4.2a on the root module: `core` imports only the standard library and the `core` and `internal` trees, `std` additionally the `std` tree, `core/types` only the standard library, and the root `internal`, `tools` and `testkit` trees the standard library and the `core`, `std`, `internal` and `testkit` trees; leaf packages never import the driver or `core/runtime`. An entry names one package (`$` suffix) or one package tree (trailing slash), never a string prefix, test files are exempt, and `go run ./tools/lintbudget` in `just lint` proves each rule against allowed, denied and lookalike imports. Existing imports the lists admit: `std` packages import the driver package as well as the floor, `internal` imports only `core/types`, `tools` imports no project package, and `testkit` imports the driver, the floor, `std` and its own `gohantest`.
