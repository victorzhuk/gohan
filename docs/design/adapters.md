## 7. Adapter mapping

The eino mapping (§7.1) was verified against eino v0.9.x (`adk`, `compose`, `components/tool`). The adk-go mapping (§7.2) describes the adapter pinned at `google.golang.org/adk/v2 v2.7.1`; its v1 predecessor was verified against adk-go v1.7.0 (`agent/llmagent`, `model`, `agent/workflowagents/sequentialagent`), retained here as dated evidence only.

### 7.1 eino

| gohan | eino |
|---|---|
| agent runtime | `adk.ChatModelAgent` + `adk.NewRunner(ctx, RunnerConfig{CheckPointStore: …})`; `Runner.Run(ctx, []*schema.Message, …)` |
| native resume | `Runner.Resume(ctx, checkPointID, …)` / `ResumeWithParams` |
| suspend from tool | `adk.StatefulInterrupt(ctx, info, state)` (*verify* callable from tool context) |
| graph flow | `compose.Graph[I, O]` / `Workflow` / `Chain` compiled to `Runnable[I, O]`; `Invoke`, `Stream`; interrupts via `compose.StatefulInterrupt`, `Resume`, `ResumeWithData` |
| checkpoint store | `CheckPointStore` backed by `Checkpoint.Data` (*verify* interface methods) |
| legacy runtime events | `AgentEvent` = `TypedAgentEvent[*schema.Message]`; `AgentAction.Interrupted` → `Suspended`; `Exit` → `Done` |
| Message bridge | `EncodeMessages` and `DecodeMessages` convert between `Message` and `*schema.AgenticMessage`; the legacy runtime uses `*schema.Message` |
| Tool export/import | `tool.InvokableTool{Info(ctx) (*schema.ToolInfo, error); InvokableRun(ctx, argsJSON string, ...Option) (string, error)}`; `StreamableTool` imported by draining |
| Model export/import | `model.ToolCallingChatModel` (*verify* name/methods) |

`Runtime.Step` installs `NewToolCallIDHandler` through `ChatModelAgentConfig.Handlers` (eino v0.9.23). The middleware transports the backend call ID into the tool context; permission, limits and journal governance remain in the integrated components. Framework callbacks/tracing are disabled by default to avoid duplicate spans.

`NewForeignModel` requires a wrapped model whose `Stream` producer stops on context cancellation. Eino v0.9.23 cannot interrupt a blocked `Recv` from the reader side. The bridge closes the reader at the next read boundary and does not emit late tools or usage. See [ADR-0250](../adr/0250-eino-foreign-model-cancellation.md).

`turnModel.call` and `einoflow`'s `turnOutput.fold` exclude identity-only `DeltaToolArgs` previews from executable calls. Legacy non-preview calls with nil `Args` remain calls. Pending calls replay before the next model invocation under their recorded identity; the checkpoint format and `replayCall` identity are unchanged.

Governed tool batches run sequentially (`ToolsNodeConfig.ExecuteSequentially`): each call's durable admission appends under an expected session version, so parallel execution of one assistant message's calls collides on that version and can drop the loser before the permission gate. Model-order execution keeps every call's identity visible to admission, permission and journal.

### 7.2 adk-go (v2)

`adapter/adkgo` pins `google.golang.org/adk/v2 v2.7.1` and targets v2 only; v1 is backport-only. Two packages ship: `adkgo` (runtime and bridges) and `adkgo/adkflow` (workflow graphs as governed flows). Both run a turn or a graph only through a real adk invocation and never fabricate an `agent.InvocationContext`.

| gohan | adk-go v2 |
|---|---|
| agent runtime | `adkgo.New(ctx, adkgo.WithStreaming(on))` returns a `*adkgo.Runtime`; one instance drives one run (`Start` binds it). `Granularity()` is `runtime.GranularityTurn`: one `Step` is one `runner.NewInMemory` invocation whose agent body performs one governed model call plus its tool batch. `Name()` is `adkgo`, `FlowKind()` is `stores.FlowAgent` (an agent flow replays from the journal across an adapter upgrade), and `BackendVersion()` is `adkgo-v2`, the checkpoint envelope `State.Backend` carries |
| agent context | the agent is `agent.New(agent.Config{Name: "adkgo", Run: …})` over the adapter's own turn node; governed components receive the runner's context and the Go `ctx` unchanged, so `RunInfo`, `Principal`, the run-scoped sink and the limits ledger stay live |
| message bridge | `EncodeMessages` and `DecodeMessages` convert between `types.Message` and `*genai.Content`; a block kind the content schema cannot carry fails with `bridge: cannot carry block kind … through adk-go` |
| tool bridge | `NewForeignTool` and `NewForeignToolWithEnvelope` import an adk `tool.Tool` into the `types.Tool` port; the bridge reads no governance field, the supplied `types.ToolSpec` is the construction choice, and `ErrAdkContextRequired` reports a foreign tool called outside a live adk context. `NewAdkTool` exports a governed gohan tool as an adk `tool.Tool` |
| workflow flow | `adkflow.FromWorkflow[In, Out](*workflow.Workflow) gohan.Flow[In, Out]` presents a workflow graph as a governed `Flow` at `GranularityTurn`. `adkflow.ModelNode` and `adkflow.ToolsNode` are the only supported way to place governed components, `adkflow.Check` audits by execution through a real adk invocation and reports nodes the builders did not build, and `Invoke` refuses with `types.ErrNoPrincipal` before any node executes |
| suspension | a live native pause with recorded interrupt ids resumes through the runner: the `FunctionResponse` answer re-runs the paused node and the approved calls execute inside the resumed activation. adk v2.7.1 routes no resume payload to a custom root agent, so when the native path carries no answer the step falls back to replay: the checkpointed pending calls execute under their recorded ids before another model invocation, and an approved call never regenerates through the model. A fresh process loses the in-memory pause to the same replay path |
| declared fallbacks | `adkgo.DeclaredFallbacks()` lists every capability gap v2.7.1 carries no mechanism for, each covered by `adkgo.FallbackReplay` (journal replay): `journal-fingerprint`, `step-notices`, `block-origin-sequence`, `cache-breakpoints` and `native-pause-resume`. An undeclared gap fails closed with `adkgo.ErrUndeclaredFallback` |
| session | sessions are the runner's in-memory sessions (`runner.NewInMemory`); durable state is gohan's: the checkpoint envelope carries the messages, the turn and the interrupt ids |

The module's release facts are in `docs/design/architecture.md` §5.

### 7.3 native

```
for turn := 1; turn <= MaxTurns; turn++ {
    req := Assemble(history)
    msg := collect(Model.Generate(req))
    append msg to history
    if no tool calls → Done(end_turn)
    for each call (sequential v0.2; ParallelTools option later): Tool.Call → append result
}
Done(max_turns)
```

Resume strategy: `Replay`.

### 7.4 Jev

`adapter/jev` implements `Decider[S, D]`: marshals `S` as state, requests output typed by `D`'s schema, maps returned probability to `Confidence`. Primary uses: router, permission gate, guards. The module ships its offline contract: the state, schema and probability-to-`Confidence` mapping, the fail-closed paths and the `gohan.decide` span are proven offline from cassette-shaped fixtures. The live transport is blocked because no official Jev API documentation, endpoint or client exists; when documentation arrives the client is implemented behind the same seam.

### 7.5 Providers

Both providers implement the provider adapter contract in `openspec/specs/model/` (error classes, fidelity declaration, cache modes, schema handling, usage, streaming, pass-through, `Raw`) and pass `conformance.Model`.

- `adapter/openai`: OpenAI and compatible endpoints (vLLM, enterprise gateways). `CacheAuto` only (provider prefix caching). `ResponseSchema` maps to strict `response_format` where the endpoint declares `Caps.Constrained`. `AffinityKey` maps to a configurable header. Unresolved image, audio and file blocks fail with `ClassPermanent` instead of encoding nothing.
  - Every chat-completions request sends `"stream": true` and `stream_options: {"include_usage": true}`, without an endpoint capability gate. Endpoints that reject either field are unsupported.
  - `Config.MaxTokensField` selects the field for `MaxTokens`: `max_tokens` by default or `max_completion_tokens` by opt-in. The request never sends both spellings. Construction rejects other values.
  - `Extra` extends the request body but cannot name governed fields, including both token-limit spellings and both streaming fields. `metadata` is reserved for run cost tags. Static and per-call `Extra["metadata"]` fail with `ClassPermanent` before transport.
  - `Priority` maps to the top-level `Config.PriorityField`. Body assembly rejects a collision with an adapter-owned field or an `Extra` key with `ClassPermanent` before transport. Construction accepts the setting. Body assembly also rejects a nonzero priority without a configured field.
- `adapter/anthropic`: `CacheExplicit` with `CacheBreakpoints: 4` (`CacheBreak` → `cache_control`), `CacheWriteTokens` from usage; `ResponseSchema` → forced tool schema; opaque `Reasoning` with signature round-trip; tool use; streaming. An image or file block without a provider ID or data fails `ClassPermanent` before transport, and audio keeps its permanent unsupported-wire refusal.

Anthropic owns tool identity and argument fragments per content-block index. Argument deltas are identity-only previews; `content_block_stop` stages its own index and emits nothing. At the terminal decision (`message_stop`, or EOF over an open tool block) the adapter validates every completed argument set before it emits any executable call or finish: a malformed completed call refuses the whole batch with one `ClassPermanent` protocol error and no usage report follows. A recognized `message_delta` stop reason followed by `message_stop` is the normal completion. An unknown stop reason, `message_stop` without a reason and EOF before `message_stop` each fail with one `ClassTransient` error, except that an open tool block stays a preview and reports `FinishMaxTokens`. Forced-schema output remains text.

OpenAI profiles can select `Config.UnaryOnly` for tool-free JSON completions. A unary profile declares no streaming, tools or constrained output. It sends `stream: false`, reads one bounded JSON response, and emits text and terminal usage through the existing model iterator. The default profile uses SSE.

OpenAI validates the whole pending `tool_calls` batch before emitting any completed call. A recognized finish reason is staged: calls and finish commit only at `[DONE]` or clean EOF, so text and identity-only previews may already have streamed when a later frame fails. `length`, `stop` with pending calls and a reasonless `[DONE]` or EOF with pending calls abandon the pending calls and report `FinishMaxTokens`. A plain `stop` without pending calls reports `FinishStop`. A reasonless `[DONE]` invents no reason.

An in-stream `error` object ends the stream once with the class of its code, or of its type when the frame carries no code. It keeps the provider message and falls back to `ClassTransient` when the code table recognizes neither. A finish reason of `error`, an unknown reason, a malformed or oversized frame, and EOF without a reason or pending calls each fail once with `ClassTransient`, unless a refusal is already staged.

`content_filter` reports `FinishRefusal`. A `delta.refusal` stages `FinishRefusal` without a text delta. It abandons pending tool calls, overrides any later finish reason and retains trailing usage. Usage appears at most once, on the committed finish chunk. A nonzero input or output total makes the wire report authoritative, and a trailing all-zero block never replaces an earlier nonzero report. An absent or all-zero report uses the estimate over the request and streamed output. Under `CacheAuto`, missing `prompt_tokens_details` means zero cached tokens. Under `CacheExplicit`, a missing `cache_write_tokens` stays zero.

Both adapters report caller cancellation as `context.Cause(ctx)`, not as a `*ModelError`, including cancellation during a blocked read, during key resolution and during terminal emission. The supervised stream in `core` reports the same cause. Provider timeouts remain classified failures. Consumer rejection ends callbacks.

### 7.6 Postgres adapter contract

- `journal`, `audit` and `events` are range-partitioned by time (daily); scheduled `postgres.Maintain` retention drops whole partitions with `DROP TABLE` rather than bulk `DELETE`. Explicit expiry and purge APIs (`EventLog.Expire`, `AuditLog.Purge`, `SessionLog.Purge`) still delete rows separately from partition maintenance. Output and session-log partitioning is not yet shipped; ADR-0073 defines the shape.
- `runs` is a small hot table (`fillfactor 70`); heartbeats are coalesced into turn writes (ADR-0048); a standalone heartbeat runs only for `Detached` runs and shielded tools longer than `ttl/3`.
- Journal entries and checkpoints are insert-then-one-update; grants and audit are insert-only.
- `Recover` reaps stale runs with `FOR UPDATE SKIP LOCKED` in batches of at most 100 and commits per batch.
- Every pool gohan uses sets `statement_timeout`, `lock_timeout` and `idle_in_transaction_session_timeout`; values are `Build` options with defaults (5 s / 2 s / 10 s).
- **No transaction may be open across a model call or a tool call.** `CompleteTx` is called inside a tool, around the business write only. `just lint` runs the stdlib-only checker in `adapter/postgres/internal/lint` as `go -C adapter/postgres run ./internal/lint/cmd/pgtxlint ../../examples/...`; a finding fails the task.
- Schema ownership, embedded goose migrations (`postgres.Migrate`, `gohan-postgres migrate`), the expand/contract skew rule, partition maintenance and `storetest.Migrations`: `stores` *Postgres schema* (ADR-0125).
- `storetest.Bloat`: 1 M reserve/complete cycles with autovacuum enabled must keep p99 `Reserve` latency under a configurable bound and dead tuples bounded.

#### Session-history transition

See [ADR-0213](../adr/0213-postgres-session-history-row-transition.md) for the deployment decision. The following commands use `DATABASE_URL` when `-dsn` is omitted. Pass `-schema` when the tables are not in the default schema.

1. **Inventory and barrier.** Inventory every reader and writer, including jobs and rollback targets. Prove that all legacy-only readers and writers have stopped before backfill, and prove it again before row-only writes. The migration marker checks a declared reader floor, not fleet membership or writer compatibility. Keep incompatible processes stopped throughout the transition.
2. **Expand.** Apply migration 10 with a reader floor that permits every pending contract migration:

   ```sh
   gohan-postgres migrate -target 10 -min-reader <oldest-serving-reader-version>
   ```

   Migration 10 creates the row and progress tables and retains `session_record.history`. The bridge release maintains both representations. Backfill may run while bridge writes continue.
3. **Backfill.** Start with a small batch and repeat bounded invocations:

   ```sh
   gohan-postgres history-backfill -batch 100 -max-batches 10
   ```

   `-batch` bounds the ordinals in each committed step. `-max-batches` bounds committed steps across the whole run; `-max-batches 0` removes the run limit. Progress in `session_message_backfill` survives interruption. Restart the command to resume committed work. Incomplete sessions reset old rows before copying, then persist the copy phase so retries do not erase copied rows.

   A divergent envelope or conflicting ordinal means the row and legacy copies disagree. A gap or count error means the rows are not contiguous or complete. A history length/version error means the legacy source is inconsistent. Stop and investigate the named session before retrying. Do not force cutover.
4. **Reconcile.** Reconcile may run during bridge writes, but separate queries do not share a snapshot and can observe concurrent changes. Stop session writes and creation before the final reconcile and keep them stopped through cutover.

   ```sh
   gohan-postgres history-reconcile
   ```

   This read-only command reports mismatches across all sessions and exits non-zero if any exist. It checks progress, history length, version, row count, ordinal continuity and envelopes. Use `-session <id>` for diagnosis, not for the final fleet-wide check. Resolve every mismatch before cutover.
5. **Cut over.** Repeat the fleet inventory and confirm that incompatible readers and writers remain stopped:

   ```sh
   gohan-postgres history-cutover -confirm-legacy-stopped
   ```

   Cutover refuses a mismatch and writes no barrier. On success it writes `session_message_barrier` with verified row and session counts. Repeating the command requires confirmation and returns the existing barrier unchanged. The barrier alone does not change a binary's mode. After the barrier, restart the service with `WithHistoryRows()` and `WithRowOnlyWrites()` to activate row reads and row-only writes. Row-only writes without the barrier fail with `ErrHistoryCutoverRequired`. Resume compatible traffic after restart.
6. **Roll back.** Stop session writes before reconstruction and keep them stopped until the legacy binary is restored. After row-only writes, rebuild the legacy array and verify envelopes, order and version:

   ```sh
   gohan-postgres history-reconstruct -verify
   ```

   Reconstruction commits per session. On error, investigate the named session and repeat after repair. Alternatively restore a consistent backup and account for subsequent writes. A downgrade without reconstruction or a consistent backup loses post-cutover writes.
7. **Retire.** `adapter/postgres/migrations-retire/00015_session_history_retire.sql` is staged outside `migrations/` and is not embedded in the current head. Promotion requires a later release, a declared reader floor of 12, a fresh backup, a final reconcile and proof that all processes referencing `history` have stopped. After row-only writes, stop writes and reconstruct before that reconcile, since the legacy array no longer receives those writes. The down section restores the column with `DEFAULT '[]'`, not its dropped data. Recover data from a backup or reconstruct it from rows after restoring the column.

Migration 00011 adds `session_erased` and `run_erased` for subject-erasure retry records.

Migration 00012 adds `notes_record.written_at` and an index on tenant and write time. Existing notes receive the migration timestamp because their original write time is unknown. A database trigger refreshes the timestamp on writes from older clients too. Apply the migration and reopen the database handle before running Working-tier expiry. An older handle returns `ErrSchemaTooOld` on note expiry. Stop the sweep before a downgrade. Rolling back removes the timestamps and cannot restore expired notes.

Migration 00013 lets `stamp_notes_write()` honor a transaction-local `gohan.notes_written_at` setting so a store clock (`WithClock`) stamps notes writes, falling back to `clock_timestamp()` otherwise. It adds `session_erased.generation` for generation-fenced subject erasure.

Migration 00014 adds `session_workspace_cleanup` for durable workspace cleanup claims and `run_eviction` for pending eviction completion. Both carry a `claimed` flag so a restart resumes cleanup without repeating completed work.

Successful history commands print summary lines on a TTY and one JSON object per run otherwise. Errors go to stderr and exit non-zero. Backfill output reports work observed in that invocation, not a fleet-wide completion proof. Use repeated small batches and the full reconcile to establish completion.

#### Migration markers

Every new migration file requires `-- +goose Up`. The exact bytes of `migrations/00003_checkpoint_input_bytea.sql` are the only historical exception. The migrator refuses altered 00003 bytes whether or not they contain the marker. Adding the marker changes the checksum and is refused.

Each contract migration must declare `-- +gohan contract after-reader N` in its Up section. The migrator refuses a declared floor above `-min-reader` and refuses a malformed marker. An absent contract marker is a review failure, not a SQL property the migrator detects. Independently verify the fleet before declaring a floor.

Do not edit or convert the pinned 00003 file in place. Any change needs a new migration version and a fleet barrier. Review any eventual replacement procedure against the immutable history and deployed binaries. Drain or stop every process holding the old bytes before relying on a conversion. Restarting readers after conversion does not protect against old writers.

### 7.7 Interop adapters

- `adapter/mcp` (targets MCP 2026-07-28, contract in `openspec/specs/interop/`): client registers server tools as `Untrusted` + `Deferred`, catalog `ttlMs` drives manifest refresh, `input_required` becomes `HumanApproval`/`AwaitingInput` and is replayed with `inputResponses` on resume, Tasks extension becomes `AwaitingTool`; server exposes one `Flow` as one MCP tool, suspensions become `input_required` with the token in `_meta`, long flows go through Tasks. Roots, sampling and logging RPCs are not used.
- `adapter/agui` (contract in `openspec/specs/agui/`): server transport for browsers and apps; `RunAgentInput` → `Send`/`Resume`, gohan events → AG-UI events, frontend tools as suspending `Untrusted` tools, interrupts ↔ `Suspended`, `Seq` as SSE id. One instance serves one configured `WithPrincipal`; the host authenticates and authorizes each request for that principal and the requested thread or run before any SSE or WebSocket handler, and the adapter never resolves a per-request principal, so a multi-principal host runs separately scoped instances.
- `adapter/a2a` (later): server maps `Flow` + `Detached` + `EventLog` to A2A tasks (`submitted`/`working`/`input-required`/`completed`/`failed`); `HumanApproval` → `input-required`; event `Seq` → status updates.
- Exposure rule: single-shot recipes via MCP; agent flows via A2A; a flow is exposed on both only with an explicit option.

### 7.8 External engines (composition first)

The engine owns the business process; gohan owns bounded runs.

| Engine | gohan call | Owned by engine | Owned by gohan | Dedup |
|---|---|---|---|---|
| Kafka consumer | `Invoke` per message (or `Resume` for correlated callbacks) | delivery, offsets, retries, DLQ | the run, its journal, audit, limits | `OperationID` = message key or business ID (ADR-0077); journal fingerprints inside the run |
| Temporal | `Invoke`/`Resume` inside an activity; suspension returned as a typed activity result; approvals arrive as signals/updates that call `Resume` | workflow history, timers, process retries, compensation, continue-as-new | same | `OperationID` = workflow ID + step; activity retries hit `ErrOperationExists` and read the result |
| Camunda / Zeebe | `Invoke` from a job worker; `HumanApproval` → BPMN user task; `Resume` from the task completion | process state, timers, incidents | same | `OperationID` = process instance + element; duplicate workers after job timeout hit `ErrOperationExists` or `ErrRunActive` |

Under `WithHost(engine)`, `Waker` and `Recover` remain gohan's for the *run* only; process-level retries and timers are never re-implemented. Engine-driven loops (engine calling `Step` inside activities) are a later mode over ADR-0076.

### 7.9 Embedded languages: definitions, expressions, scripts

Three tiers, one contract each:

| Tier | What it is | v1 | Requirement on the language |
|---|---|---|---|
| Definitions | `core/flowdef` data model, compiled by `std/flow.Compile` into recipes | yes | a parser producing `flowdef.Definition` |
| Expressions | routing and transforms over run `Data`, evaluated by an `ExprLang` | yes | `Deterministic + StepLimit` (+ `TypeCheck` preferred) |
| Scripts | Turing-complete programs calling governed components via injected host functions, resumable across suspension | later | `Hermetic` + (`Deterministic` for replay over journaled host calls, or `Snapshot` / `Continuations` for native suspension) |

```go
type Capability uint

const (
	Deterministic Capability = 1 << iota
	StepLimit
	MemoryAccounting
	TypeCheck
	Hermetic
	Snapshot
	Continuations
)

type Lang interface {
	Name() string
	Capabilities() Capability
}

type ExprLang interface {
	Lang
	Compile(src string, env ExprEnv) (Program, error)
}

type Program interface {
	Eval(ctx context.Context, data Data, budget ExprBudget) (Value, error)
	Cost() CostEstimate
}

type DefinitionParser interface {
	Lang
	Parse(src []byte) (flowdef.Definition, error)
}
```

`flowdef.Definition` (borrowed from the Serverless Workflow vocabulary, trimmed to gohan's seams): `call` (flow | tool | model by registered name, typed `In`/`Out`, optional `approval: required` → forces `Ask`), `do`, `for` (with a mandatory `max`), `fork` (with a mandatory `parallelism`), `switch` (expression or `Classify`), `try` (step-level catch → fallback step; model/tool retries stay in the chains), `wait` (→ `Scheduled`), `listen` (→ `AwaitingExternal` with a correlation key), `set` (expression), `raise`. Each step has `input`/`output` expressions over a run-scoped `Data` object. Steps map onto `std/flow` recipes (`Pipeline`, `MapReduce`, `Route`, …) and the agent flow; nothing in a definition or expression can call a tool, a model or `suspend` directly.

`Build`: parse with the declared front-end → validate every `call` against the registry (`stack.RegisterFlow(name, flow)`, tools by name) including `In`/`Out` schemas → compile expressions with the configured `ExprLang` and reject any referencing host calls → hash the canonical JSON form into the manifest (ADR-0081) → `Explain` prints the compiled definition in canonical form. `Build` refuses an `ExprLang` lacking `Deterministic + StepLimit`, and a `ScriptLang` role entirely in v1.

Adapters: `adapter/cel` (default `ExprLang`; non-Turing-complete, linear evaluation, cost estimate and runtime cost limit, type-checked against the `Data` schema); `adapter/lispico` (definition front-end; `ExprLang` if go-lispico declares `Deterministic + StepLimit` for a restricted evaluation mode; the `Continuations` route for scripts is the natural Lisp option and is tracked in Q21); `std` ships the JSON/YAML front-end with no dependencies. `adapter/starlark`, `adapter/goja`, `adapter/wasm` are possible later under the same matrix and none is required.

### 7.10 Redis adapter contract

`github.com/victorzhuk/gohan/adapter/redis` owns only the cross-process slice. One rate-limited bucket per pool name is shared by every service, with class admission (`Interactive` holds a reserved share, `Agentic` sits between, `Batch` defers while the interactive queue-wait exceeds its threshold), and a `pool/day` breaker gates the day's spend. One shared `EventLog` lives on Redis streams and implements `stores.EventLog` and `stores.CompactionEventAppender`.

Rates and stamps are decided by Redis server `TIME`; callers pass durations and never instants for limiter decisions. A caller-supplied event instant is recorded as given, exactly as the memory and Postgres stores do, and `EventLog.Expire` compares that recorded instant with the horizon, so retention never depends on the adapter reading the caller's clock. Wiring stays a `Build` caller concern: setting `ModelProfile.QuotaPool` means supplying `redis.NewPool(client, redis.PoolConfig{Name: profile.QuotaPool, ...})`. No core port changes and no other store port is implemented.

Every retained record is a `stores.RecordEnvelope` through the schema registry, and keys are tenant-scoped under the configured prefix.

Conformance: `storetest.EventLog` plus module scenario tests under testcontainers; `just adapters-verify` verifies the module from an isolated copy against the published root.
