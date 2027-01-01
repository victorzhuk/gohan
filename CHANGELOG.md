# Changelog

Changes to the `github.com/victorzhuk/gohan` root module and separately versioned integrations are documented here. Format: Keep a Changelog 1.1.0. Breaking changes while modules are `v0.x` are listed under *Breaking* (`docs/design/compatibility.md`).

## [Unreleased]

## [0.4.10] - 2027-01-01

### Root module

#### Changed

- PostgreSQL is eligible for independent release verification. Its isolated checks now require the shared query and store conformance suites.
- The Anthropic, HTTP API and PostgreSQL adapter checkouts and their release verifier now require root `v0.4.9`. This root release does not publish new adapter versions.

## [0.4.9] - 2027-01-01

### Root module

#### Added

- `std/notify`: `ClientBinder` binds a shared egress-checked HTTP client to a sink copy without mutating the shared notifier.
- `core/stores`: exported `ValidateMemoryValue` so callers enforce the memory value schema before writes.
- `core/types`: `DeltaSignature` carries an opaque reasoning signature distinctly through streamed model chunks and message assembly.

#### Changed

- `core/chains`: moved `EmbedFunc`, `EmbedMiddleware`, `TranscribeFunc`, and `TranscribeMiddleware` from `std` into `core/chains`; `std` keeps type aliases for source compatibility.

#### Fixed

- Permission gate rejects invalid decision confidence and does not let standing grants override a decider outage. Approver separation applies at every risk tier.
- `Continue()` cannot approve a human-approval checkpoint. Chained resumes preserve the verified approver, and idempotent replay requires session write authority.
- Takeover fences new work on the same Stack. Native conversation construction rejects duplicate tool names.
- Subject erasure requires owner authority or `session:erase`. It checks store support before deleting sessions and fences stale completion on generation-aware stores.
- Native history and checkpoints apply configured redaction. Residency checks include store overrides on native, foreign, and generic conversations.
- Run stores with progress recording preserve turn, cost, token and admitted-call progress at recoverable boundaries.
- Recovery skips checkpoint-dependent work without a checkpoint store, propagates lookup errors, replays no settled resume decision and serializes concurrent re-drives.
- A stalled consumer can detach instead of preempting. Cancellation keeps settled results and terminal records. Repeated shutdown shares one outcome. A replacement Stack can retry eviction cleanup when its run store retains pending IDs. Remote attach reports a missing terminal record.
- Telemetry spool preserves synced records across failed appends and removes acknowledged records during subject erasure. Export counts in-flight work and redacts eval reasons.
- Online evals preserve run identity and admission limits across score windows. Lazy startup requires the same judge calibration as `Start`. Calibration accepts exact error bounds, and release gates reject `NaN`.
- Notice delivery enforces the egress policy. Webhook notices reject non-HTTP(S) URLs before dialing, and a blocked head item no longer stalls the outbox.
- Tenant-scoped key sources fail closed when the principal or tenant is missing.
- Egress clients strip `Authorization` and `Cookie` on cross-origin redirects, accept IPv6 literals and explicit default ports, and bound each request under one deadline.
- Skill scripts run with quoted arguments and re-verified content pins. Filesystem skill sources refuse symlinked intermediate directories and accept CRLF frontmatter.
- Taint windows bound oversized blocks, and secret scanning uses a rolling-hash index.
- Guards and redaction recurse into document, tool-result, and reasoning blocks. Stream redaction carries partial markers across chunks without corrupting pseudonyms.
- Notes and memory writes enforce context guards, redaction, and rewrite rules. Output reads cap pages and truncate on rune boundaries outside secret markers.
- Sandbox reads are bounded, workspaces close under a fresh deadline, and overlapping secrets redact longest-first.
- Exec tools sync configured timeouts and report clean exits correctly. Tool-search activation and saves no longer overwrite checkpoint data.
- Context truncation and summarization keep tool-use/result pairs intact, and clearing tool results preserves unmatched results.
- Cache keys marshal durations, hash maps deterministically, and validate scopes; prefix memoization is per-instance and store-consistent.
- The declarative flow runtime replays suspensions by step path across nested control structures and handles listen payloads and try control errors.
- Extraction and structured output validate schemas and bounds, include error text in repair turns, and keep partial views string-safe.
- RAG retrieval enforces stack governance and principal propagation; fork waves respect the resolved parallel-child limit; route clones candidates.
- Circuit-breaker probes release admission on every exit. Hedge debits budgets on fire and emits fired/won metrics. Retry preserves transient classification across admission refusal. Limits release once.
- Flags evaluate every key before a taint ask and wake watchers on deny or expiry. State patches apply nested null replaces and preserve exact 64-bit integers.
- Journal persists completed shielded side effects on disconnect and fails closed on fingerprint lookup errors. Verify reconciles nil journals to unknown. The explain handler returns correct problem statuses, and manifests reject duplicate entries.
- Notice egress policy binds caller-supplied clients too, and filtered notice lanes no longer reserve unrelated notices ahead of due ones.
- Pinned skill scripts attest the exact executed bytes, and symlinked path components are refused during open.
- Custom redaction detectors reach nested document and tool-result content; memory writes redact identifiers and keep stored JSON valid, and memory reads preserve source provenance.
- `read_output` returns full content for unqualified reads and exact requested ranges; oversized sandbox files spill to an output reference instead of failing.
- Sandbox release completes its cleanup record under cancellation, and exec advertises its effective timeout.
- Consumed-checkpoint recovery respects session control state and lease admission and fences admission against shutdown across the gate wait and token consumption; edited approval arguments are redacted in both checkpoint representations.
- A suspending batch settles every child: a parked child is never persisted as `not_executed`, a sibling history append failure surfaces instead of saving an incomplete parent suspension, and nested resume does not double-count restored child cost.
- Declarative `CallFlow` admission rejects cyclic graphs and bounds recursive depth, admits a child-declared tool for the nested definition, routes external listen delivery through Resume and Recover, and composes journal call IDs from run identity and a try-branch discriminator.
- An Unknown verification entry stays recheckable so recovery settles the effect once authoritative state is available; the cached-prefix estimate excludes the post-`CacheBreak` suffix; spool Flush/Shutdown count retained records; online judge retries charge usage reported on terminal errors; structured validation compares integers and bounds exactly.
- Cache-hit metrics admit the `version` label through registration and emission.
- Memory stores: `Link` rejects cycles and deleted-child subtree checks no longer panic; `MemoryJournal` refuses double complete; `MemoryOutputs.EraseSubject` counts only deleted refs; cascade dependents receive the caller context.

### Integrations (separate modules)

#### Breaking

- `adapter/openai`: `Config.MaxTokensField` selects `max_tokens` (default) or `max_completion_tokens`. Both spellings are reserved and cannot be set through `Extra`.

#### Added

- `adapter/openai`: `Config.UnaryOnly` enables tool-free JSON completions.
- `adapter/openai`: `WithStreamUsageObserver` exposes reported stream token counts before the terminal chunk.

- `adapter/eino`: `NewForeignModel` wraps an eino `model.ToolCallingChatModel` as a governed `types.Model`: message conversion at the eino model boundary, per-call tool binding, indexed stream folding with complete tool-use blocks, final-chunk usage with an estimated fallback, and declared request-surface refusals. Construction accepts only `PlatformKey`; the wrapped model owns its credential.
- `adapter/openai`: `NewEmbedder` serves `/v1/embeddings` with order-preserving batch splitting, declared per-request item and token limits, dimensions selection, per-vector provenance from the served model, and fail-closed tenant key resolution. Construction needs no chat streaming or fidelity declarations.
- `adapter/openai`: `NewTranscriber` serves `/v1/audio/transcriptions` with `gpt-transcribe` declared, multipart audio upload from inline bytes or a caller-supplied blob reader, language and prompt hints, duration usage and serving-version provenance, and fail-closed tenant key resolution. Construction needs no chat streaming or fidelity declarations.
- `adapter/postgres`: durable `SessionWorkspaceCleanup`, `RunCostRecorder`/`RunSpendRecorder`, `RunEvictionCompleter`, fenced `Runs.Start`, and a run-ID reuse guard, with runtime-fence and runtime-cleanup migrations.
- `adapter/redis`: `EventLog` implements `stores.EventEraser` (`EraseRuns`) and `stores.RunEventExpirer` (`ExpireRuns`).
- `adapter/mcp`: durable detached task rows with `tasks/get` polling, cancellation, and ordered wire updates.

#### Changed

- `adapter/openai`: marked strict function tools carry `strict: true`. Unsupported strict schemas fail before the request is sent.
- `adapter/eino`: raised the eino pin from v0.9.1 to v0.9.23.
- `adapter/openai/v0.1.2` published; requires root `v0.4.6`.
- [`adapter/eino/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/eino/v0.1.2) published; requires root `v0.4.6`.
- [`adapter/openai/v0.1.3`](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.3) and [`adapter/openai/v0.1.4`](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.4) published; require root `v0.4.6`.
- [`adapter/anthropic/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/anthropic/v0.1.2) published; requires root `v0.4.6`.
- [`adapter/adkgo/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/adkgo/v0.1.2) published; requires root `v0.4.6`.
- [`adapter/httpapi/v0.1.1`](https://github.com/victorzhuk/gohan/releases/tag/adapter/httpapi/v0.1.1) published; requires root `v0.4.1`.
- [`adapter/mcp/v0.1.2`](https://github.com/victorzhuk/gohan/releases/tag/adapter/mcp/v0.1.2) published; requires root `v0.4.1`.
- `adapter/eino`, `adapter/adkgo`: graph export enforces governed node audit from builder-owned component identity and fails closed on an unverified graph.
- `adapter/httpapi`: `EraseReport` carries `grants`; OpenAPI models the security scheme, `413` on `sendRun`, and `503 application/problem+json` on `/readyz`.

#### Fixed

- `adapter/postgres`: migration 12 starts the retention clock for existing notes at migration time. Apply it before enabling Working-tier cleanup.
- `adapter/postgres` now requires gohan `v0.4.8` so standalone builds resolve Working-tier note retention and maintenance.
- `adapter/redis`: event expiry keeps paginated runs indexed by the oldest surviving event.
- `adapter/anthropic`: truncated tool calls emit each argument fragment once.
- `adapter/openai`: ignore negative reported token counts and preserve earlier valid stream usage.
- `adapter/adkgo` and `adapter/httpapi`: use the security-fixed x/net v0.64.0 dependency.
- `adapter/openai`: streamed tool calls preserve name fragments and reject changed or missing identities.
- `adapter/openai`: every chat-completions request sets `stream: true` and `stream_options.include_usage: true`, including requests to gateways.
- `adapter/openai`: in-stream errors are classified by provider code or type and retain the provider message.
- `adapter/openai`: refusal deltas report `FinishRefusal` and discard pending tool arguments. No later finish reason overrides a staged refusal.
- `adapter/openai`: reported usage totals take precedence over estimates. An all-zero report counts as absent and never replaces an earlier report, and an absent cache-write count stays zero.
- `adapter/openai`: caller cancellation returns the context cause without a model error, including during key resolution and while a response is read.
- `adapter/openai`: `Extra["metadata"]` cannot override run cost tags.
- `adapter/eino`: the foreign model bridge preserves tool-result order, rejects unsupported nested result content, caps accumulated tool arguments, and suppresses late tools and usage after cancellation. Wrapped models must terminate their streams when the call context ends.
- `adapter/anthropic`: stream read failures are classified as transient, estimated output usage is marked, and repeated open block indices are refused. The default client bounds connection phases without a whole-stream timeout.
- `adapter/anthropic`: caller cancellation returns the context cause without a model error, including during key resolution, error response reads, and terminal emission. The default client preserves custom HTTP transports.
- `adapter/mcp`: imported results are bounded and non-text blocks receive markers. Detached tasks retain caller identity.
- `adapter/e2b`: unary envd calls have a 30-second bound unless the caller's deadline is earlier.
- `adapter/postgres`: the run mailbox accepts cancellation while a run is resuming.
- `adapter/postgres`: retention sweeps preserve protected rows during partition upkeep. Run eviction and session cascades remove run events in the same transaction.
- `adapter/postgres`: `SetGeneratedTitle` decodes payload as UTF-8 JSONB and checks principal authority; `Outputs.EraseSubject` no longer leaks shared blobs and locks concurrent claims; audit hash and compaction equality match `core/stores` with `Purge`/`reseal` serialized in one advisory-locked transaction; `Runs.Signal` locks the run row; `Journal.Unknown` returns completed provisionals and settlement mirrors the memory contract; `SessionLog.Sessions` orders by last activity with a stable tie-break and filters `ControlAgent`.
- `adapter/redis`: `EventLog` expiry index updates atomically in Lua; `afterSeq < 0` on an empty stream and `MAXLEN` gap detection are handled; `Pool.Spend` expiry extended and finite non-negative cost validated.
- Providers: resolved credentials are redacted from provider-controlled error fields; native compaction aligns wire shapes and applies `noRedirects`; OpenAI audio/embedding/transcription bounds and Anthropic cumulative usage/refusal precedence are enforced; SSE treats CR as a line ending and suppresses one following LF.
- Runtime/language adapters: full `ToolUse` identity bound and target tool name validated; ADK checkpoint no longer duplicates the pending assistant turn and marshal errors propagate; Eino maps multimodal blocks and unifies live/replay tool result shape; CEL/Lispico bound conversion work under `ExprBudget`; Jev enforces full JSON Schema constraints; OpenFeature returns the caller default on ERROR; otel `MaxInstruments` reservation is atomic; Langfuse verifies score event IDs and skill content bytes.
- Interop: MCP wires credentials and run attribution, enforces manifest-drift revocation, and polls real task results; AG-UI binds WebSocket target scope, preserves frame order across mid-event reconnects, and supports validated `EditArgs` resume; httpapi fences `CancelRun` to the URL runID and adds rolling SSE write deadlines.
- `adapter/docker`: the Exec policy deadline starts after attach so setup latency is not charged to the budget, a finished exec is re-inspected before the kill path, and egress anchors attach only fixture networks the daemon still holds.

## [0.4.8] - 2026-12-13

### Root module

#### Added

- `stores.NotesRetentionPurger` optional interface for Working-tier note expiry; `MemoryNotes` adds `PurgeNotes`, `PurgeMemory` and `EraseNotes`.

#### Fixed

- `Stack.Maintain` expires notes by last write under each tenant's Working policy. Notes survive conversation expiry and remain subject to holds and explicit erasure.
- In-memory subject entries expire at the earlier of the tenant's Working deadline and the store TTL.
- Conversation cleanup preserves later runs on the same session, including resumes. A retry or late attach stops at the run boundary even when feedback follows it in the log.
- Model streams enforce first-chunk and idle timeouts independently. Hedge delays use the primary profile's P90.
- `Build` rejects nonfinite cost and sandbox limits and warning ratios.
- API checks allow additive methods on the two core handles and detect changes to generic and nested field types.
- The scenario ledger rejects unregistered spec IDs. Scheduled engine checks require a passing result for each named scenario.
- Updated the install, compatibility and adapter release docs for root `v0.4.7` and the published adapter releases.

## [0.4.7] - 2026-12-11

### Root module

#### Added

- Added an opt-in same-endpoint retry for HTTP 429 responses before the first chunk.

## [0.4.6] - 2026-12-10

### Root module

#### Breaking

- Replace `bounds:"min=1,max=10"` with `min:"1" max:"10"`. The same tags now declare schema and local bounds. Remove `bounds:"-"` and omit `min` or `max` to leave a value unbounded.
- Remove `structured.ReasonFirst` and `structured.NewReasonFirst`. Keep the schema in `ModelOptions.ResponseSchema` for constrained output. Use a separate unconstrained model call if the workflow needs a reasoning phase.
- Refusal phrases match whole string values after trimming whitespace, folding case and ignoring trailing `.`, `!` and `?`. Longer answers that contain a phrase no longer count as refusals.
- `std/evals.Case` gained `InputRaw`, `ExpectedRaw` and `Meta`. `std/evals.Side` gained `CaseFlow`. Unkeyed composite literals over these types break. Keyed literals are unaffected.

#### Added

- `Stack.Maintain` sweeps session retention by tenant, expires eligible events and evicts finished runs. Stores can opt in to retention listing, purging, eviction and event expiry. Hosts own scheduling and backend upkeep.
- `Stack.Close` releases stack process state after a successful `Shutdown`. Closed stacks still refuse new runs.
- `RunLimits.MaxTotalTokens` caps measured usage across a run tree without relying on prices. The limit steps warn at the soft threshold and abort above the cap. `MemoryRuns` preserves the spend across suspension and resume.
- `Stack.RecipeModelFor` and `RecipeCall.Invocation` run a recipe under a selected flow's chain, instruction, ceiling and limits, inheriting the run's ledger or seeding a fresh one.
- `flow.WithFlow` selects that policy for `Extract`, `Classify` and `Quarantine`.
- `chains.UsageRecorder` receives one record per ledger charge, reported or not, without a credential identity.
- `types.Embedder` embeds a batch of texts into ordered vectors, each recording the serving model version and dimension count. `Caps.Embed.Dimensions` declares the supported sizes; failures carry the model error classes with parsed `RetryAfter`, and absent provider usage is estimated, never zero.
- `std.EmbedTelemetry`, `std.EmbedCost` and `std.EmbedRetry` compose an embed call: one `embeddings` span per call, run-ledger charging priced from `Pricing.Input`, and retry that never replays a partially billed batch. `chains.AccountingSnapshot` exposes accumulated input tokens.
- `types.Transcriber` transcribes audio into text with the detected language and billable duration. `Caps.Speech.MaxAudioBytes` bounds the input; failures carry the model error classes with parsed `RetryAfter`, and a URL or over-cap input is refused before transport.
- `std.TranscribeTelemetry` and `std.TranscribeCost` compose a transcribe call: one `transcribe` span per call and run-ledger charging priced from `Pricing.AudioSecond`. `chains.AccountingSnapshot` exposes accumulated audio seconds.

#### Fixed

- Ordinary session deletion and purge remove run events and pending notices. An active lease or legal hold on a linked descendant protects the subtree.
- Late attach resolves terminal runs from durable state. Failed input appends clear local tracking without releasing the durable lease.
- Generated titles release their claim on every exit and cannot overwrite a concurrent rename.
- Builds from one preset or its copies share the per-profile and per-credential `MaxInFlight` limit.
- The chat span ends once on every model-call exit and the run identity forwards gauges. `Online.Shutdown` returns within its context and reports unacknowledged records as unresolved. Judge parsing ignores list numbering and returns an unscored result when no score exists.
- Caller cancellation skips fallback breaker accounting and preserves the endpoint's failure history. It never enters retry or failover, and the supervised model stream reports the caller's cause.
- The standard model chain selects the actual fallback endpoint and shares stack admission with direct recipe calls. Retries release their slots during backoff and honor capped `Retry-After` delays. Hedge branches cannot overlap on one endpoint, and the secondary cannot take a half-open probe.
- `Extract` and `Quarantine` check the effective schema before typed decode on both response paths. Repairs decode into fresh values and never return failed payloads. `Partial` validates parsed values; `PartialView` remains unvalidated.
- Numeric enum tags on numeric fields produce JSON numbers in derived schemas. Extraction compares numbers without rounding, so adjacent large integers remain distinct.
- Extraction and titles honor `FinishRefusal` without decoding or repairing the payload. JSON refusals record one `gohan.model.refusal_as_json` count per invocation.
- OpenAI cached input and cache writes count once in usage-based budgets.
- A redirect refuses a successor that cannot serve the request's temperature, tool choice or response schema.

## [0.4.5] - 2026-12-03

### Root module

#### Fixed

- Recovered native runs enforce the inherited wall-clock budget saved at suspension.
- Recovered primary runs use the configured consolidation and terminal evaluation. Recovery sends terminal notices to the run's stored endpoint.
- `Cancel` reaches a live resumed run even when the runs store cannot look up a run by session. The memory store accepts cancellation in `Resuming` as well as `Running`.

## [0.4.4] - 2026-12-03

### Root module

#### Fixed

- Context truncation keeps the anchor and drops the oldest eligible turns first.
- `Build` hashes admitted tools in the release manifest, checks pins against them and uses the manifest ID as the default run release identity.
- Memory notes hide expired entries and own their stored values and origins. Tool argument validation rejects trailing data.
- Hedged winner usage is settled once, and a wall-clock limit reached during retry reports `MaxWallClock`.

## [0.4.3] - 2026-12-01

### Root module

#### Fixed

- `Resume` refuses with `ErrSessionHandedOff` while the session is under human control, before it admits a run or consumes the token. `Send`, `Continue` and `Resume` share one control read.
- `TakeOver` refuses before any effect on a session log without both control ports, a token without an expiry binding or an unauthorized operator, in that order. It records the `handoff_accepted` audit entry and moves control to the operator before it signals the run or expires the token, so a later failure leaves a retry that converges. `HandBack` and `OperatorSend` audit before their first effect.
- Control transitions are recorded in the stack's `AuditLog` when the context binds no decision audit.
- The PostgreSQL `Control` read takes no row lock.
- With built-in stores, `EraseSubject` resumes interrupted erasure using recorded session and run IDs. A retry removes events for recorded runs when an event eraser is wired. Memory records last for the process lifetime. `EraseReport` gains `Grants`, and `BlobRefs` includes archived sessions.
- Subject erasure records runs removed by registered dependents for sessions named in the erasure. Other cascade removals use the ordinary deletion path.
- Subject erasure loads no session history in the driver, erases redaction maps in one call and sorts blob-ref lists once.
- `MemoryGrantStore` drops expired grants at the next put or lookup of their session.
- The filesystem skill source refuses a resource above 64 MiB when `Resource` opens it and fails the read when a file crosses the cap while it is served. It hashes resources through a streaming digest with one 32 KiB buffer.
- `task api:check` compares each module with its newest stable tag before HEAD. A tag on the candidate commit is never a baseline, a release retry compares with the release it follows, and the task fails when no module was compared.
- Every master push keeps its own CI run, so a superseded push keeps the exact-commit run the release gate requires.
- The release CI gate re-reads the run after its jobs and refuses an attempt that changed in between.
- `release.yml` runs `task api:check` in its own step with a timeout that contains the task's budgets.
- Performance CI cancels superseded pull request runs.

#### Breaking

- `EraseSubject` refuses before any removal when the wired approval grant store does not implement `permission.GrantEraser`. Implement the interface on a custom grant store.
- `SetControl` admits by target value: `ControlHandoffRequested` admits the owner or `session:write`; every other value still needs `session:control`.
- Stacks with an `AuditLog` now record control transitions (`handoff_accepted`, `handoff_completed`, `operator_message`, `handoff_requested`) without a context audit binding.
- A skill resource above 64 MiB is refused when served (`skills.ErrFileTooLarge`), not only when hashed. `load_skill` fails `Permanent` when the loaded tree no longer matches the pinned hash.

#### Added

- `stores.ErasureCompleter`, `stores.RedactionMapBatchEraser`, `stores.HistoryBlobRefs` and `stores.ErasedSessions.BlobRefs`.
- `stores.SessionErasureDependent` and `stores.RunErasureCompleter`, for recording and completing run erasure.
- Scenarios `redaction.erasure-resumes-after-events-failure`, `stores.run-erasure-record` and `stores.erasure-cascade-records-runs`.
- Scenarios `flow.resume-under-human-control-refused`, `flow.takeover-refused-before-effect`, `flow.handoff-request-needs-session-write`, `redaction.erasure-resumes-after-failure`, `redaction.erasure-refuses-unerasable-grants`, `redaction.erasure-reports-archived-blobs`, `redaction.erasure-reports-grants`, `permission.expired-grants-pruned`, `model.tool-args-stream-cap`, `skills.body-pinned-at-load`, `runtime.adkflow-tool-use-block-identity`, `runtime.adkflow-check-entry-input`, `runtime.adkflow-check-probe-deadline`, `agui.websocket-delivery-bounded`, `runtime.eino-seed-keeps-empty-turn`, `languages.negative-budget-refused`, `languages.budget-overrun-classified`, `sandbox.empty-allow-denies-under-allow-private`, `sandbox.mapped-range-entry-stripped`, `sandbox.docker-ipv6-default-deny`, `sandbox.docker-resolver-link-local-refused`.

### Integrations (separate modules)

#### Breaking

- `adapter/docker`: a nonempty `Egress.Allow` requires `ip6tables` in the base image. `Open` refuses more than 16 literal allow hosts.
- `adapter/adkgo`: `adkflow.Check(wf, in...)` takes the entry input as a variadic argument.

#### Fixed

- `adapter/openai` and `adapter/anthropic`: a streamed tool call whose argument fragments exceed `types.MaxToolArgsBytes` ends the stream with a permanent model error before the set is buffered. Both adapters require root `v0.4.2`.
- `adapter/openai`: usage estimation keeps a tally instead of the streamed text. The `Transport` contract names who owns redirect refusal.
- `adapter/e2b`: an empty allow list denies all egress under `AllowPrivate` too, and an allow entry covering IPv4-mapped IPv6 space is judged by the IPv4 range it covers.
- `adapter/docker`: networked workspaces enforce the egress policy over IPv6 as well as IPv4. Link-local nameservers get no ACCEPT rule under either policy. Docker installs each family's rules in one operation. An empty allow list still opens without a network or firewall dependency.
- `adapter/adkgo`: a model stream folds into at most one tool-use block per call ID, so a zero-argument call is kept and repeated fragments no longer duplicate a block. `adkflow.Check` takes the entry input as its second argument and returns at its five-second deadline even when a node ignores cancellation.
- `adapter/agui`: the WebSocket transport also bounds the cumulative time one connection spends inside frame writes to two minutes, then closes the connection.
- `adapter/eino`: a history seed keeps one role message per source message, including empty and attachment-only messages.
- `adapter/cel`: a negative `Steps`, `Bytes` or `Duration` fails with `ErrInvalidBudget`; a budget deadline reports a budget overrun even when the caller cancels in the same instant.
- `adapter/mcp`: tests pin const and enum equality across numeric representations.
- `adapter/postgres`: migration 00011 adds `session_erased` and `run_erased`; the staged history-retire migration moves to 00012 with reader floor 12. `SessionLog` control writes admit `session:write` for `ControlHandoffRequested` and `Control` takes no row lock.

## [0.4.2] - 2026-11-30

### Root module

#### Fixed

- `TakeOver` checks the session log's control interfaces before cancelling the run or expiring its token.
- `Stack.EraseSubject` removes grants for deleted sessions when the grant store supports erasure.
- Direct resume uses the same lease TTL as the runs store.
- `task api:check` selects the latest stable baseline. Tagged release checks exclude the tag being verified.
- Remote tag lookup resolves both annotated and lightweight tags.
- New pushes no longer cancel running master CI jobs. Pull requests still cancel superseded runs.
- `task test:race` caps package and test parallelism at two and sets `GOMAXPROCS=2`.
- The overview lists deferred scenarios and checks them for drift. `subflows.child-events` is no longer deferred. `tools.activation-persists-across-resume` remains deferred until a test exercises resume.

#### Breaking

- Tool arguments larger than 1 MiB fail with `ToolArgsError{Reason: "too_large"}` before tool execution. Keep arguments within the byte limit.
- The filesystem skill source rejects a `SKILL.md` larger than 1 MiB or a resource larger than 64 MiB with `skills.ErrFileTooLarge`. Reduce oversized files before loading the skill.
- `TakeOver` on a session log without both control interfaces fails without side effects. For operator takeover, implement `SessionControlReader` and `SessionControlWriter` or use a store that supplies both.

#### Added

- `types.MaxToolArgsBytes` and `skills.ErrFileTooLarge`.
- Optional `permission.GrantEraser`, implemented by `std/permission.MemoryGrantStore`.
- Coverage for `tools.args-size-limit` and `skills.source-refuses-oversized-files`.

### Integrations (separate modules)

#### Changed

- `adapter/adkgo/v0.1.0` published; requires root `v0.4.1`.
- `adapter/agui/v0.1.0` published; requires root `v0.4.1`.
- `adapter/anthropic/v0.1.0` published; requires root `v0.4.1`.
- `adapter/cel/v0.1.0` published; requires root `v0.4.1`.
- `adapter/docker/v0.1.0` published; requires root `v0.4.1`.
- `adapter/eino/v0.1.0` published; requires root `v0.4.1`.
- `adapter/httpapi/v0.1.0` published; requires root `v0.4.1`.
- `adapter/jev/v0.1.0` published; requires root `v0.4.1`.
- `adapter/langfuse/v0.1.0` published; requires root `v0.4.1`.
- `adapter/lispico/v0.1.0` published; requires root `v0.4.1`.
- `adapter/mcp/v0.1.0` published; requires root `v0.4.1`.
- `adapter/openai/v0.1.0` published; requires root `v0.4.1`.
- `adapter/openfeature/v0.1.0` published; requires root `v0.4.1`.
- `adapter/otel/v0.1.1` published; requires root `v0.4.1`.
- `adapter/redis/v0.1.0` published; requires root `v0.4.1`.
- PostgreSQL pins root `v0.4.1` but has no release in this wave. E2B retains `v0.2.0` and remains blocked on live conformance.

#### Fixed

- Docker conformance finds its Alpine package cache from the adapter package, including when the verifier runs outside the workspace.
- `adapter/adkgo`: graph flows skip identity-only tool-call previews and non-text deltas. The `adkflow.Check` probe gives routed nodes a five-second deadline and reports probe errors. Nodes must honor cancellation for the deadline to stop them.
- `adapter/eino`: a history message with several tool results produces one tool message per result, in order, without dropping the original text.
- `adapter/openai`: a caller-supplied `*http.Client` without a redirect policy no longer follows redirects. The adapter leaves the original client and any explicit policy unchanged.
- `adapter/agui`: each WebSocket frame write has a 30-second deadline. A failed write closes the connection so a stalled client cannot hold the run open.
- `adapter/docker`: an unparsable CPU, memory or disk limit makes `Open` fail. Multicast resolvers no longer get an exception under `DenyPrivate`.
- `adapter/mcp`: integer literals that fit in a 64-bit integer retain their precision during input, `const`, and `enum` validation. Trailing JSON is rejected.
- `adapter/cel`: an expired caller deadline returns the context error, not an evaluation budget error.
- `adapter/e2b`: link-local entries are removed under either egress mode, and multicast entries under `DenyPrivate`. If filtering removes every allow entry, the adapter disables internet access.
- `adapter/postgres`: `SessionLog` implements `SessionControlReader` and `SessionControlWriter`, so takeover and handoff persist their control state.

## [0.4.1] - 2026-11-29

### Root module

#### Fixed

- The YAML front end decodes unquoted fractional and exponent numbers as JSON numbers, so `minimum: 0.5` in a schema doc no longer becomes the string `"0.5"`.
- `CanonicalJSON` keeps every number in a call schema doc verbatim instead of rounding it through `float64`.
- `CanonicalJSON` keeps nil switch cases distinct from an empty case list. Validation still rejects switches with no cases.
- The taint report is ordered by argument path, so the deny reason and audit record no longer depend on map iteration order.
- `ToolFingerprint` gives arguments it cannot canonicalize a distinct identity per raw argument set instead of one shared identity.
- `CanonicalJSONValue` refuses numbers whose literal digit count plus absolute exponent exceeds 4096 before big-integer arithmetic. This closes a CPU and memory exhaustion path through model-emitted tool arguments.

#### Breaking

- An unquoted fractional or exponent number in a YAML flow definition now decodes as a number everywhere. Quote the scalar (`"1.5"`) where a string field must keep it.

#### Added

- `task test:properties` runs every root module property with 1000 draws by default. CI runs it on every push and pull request.

## [0.4.0] - 2026-11-28

The root `v0.4.0` was published on 2026-11-29. Integration changes below describe the checkout, not an integration release. Integrations have independent versions and require separate verification and publication.

### Root module

#### Changed

- Entry and release documents describe the integrated tree: the architecture links the executable quickstart, states the Go 1.27.4 and standard-library-only baseline, carries the complete package map and separates each adapter's `go.mod` pin, verifier-required root and verifier status; `Taskfile.yml` is the command inventory; `CONTEXT.md` defines single and approved multiple scenario owners; dated publication evidence sits apart from current guidance.
- A `ToolResult` with `Succeeded` and a non-nil `Error` is refused; `Failed` with an error and valid results pass through unchanged.
- `ActiveRun` trusts `RunForSession` liveness and accepts a local candidate only when its run id matches; stores without the finder keep the `ByID`/`RunActive` fallback.
- `Cancel`, `TakeOver`, session delete, fork, erasure and the workspace-cleanup claim propagate a failed lease probe instead of treating it as an absent lease. Bool-only stores keep their behavior.
- The `core` driver appends session history through one shared path and adopts the version the store returns on every write, native conversation constructors share one refusal and preparation path, recovery shares one redrive tail, and preview deltas accumulate in a string builder. Behavior is unchanged.
- `std/telemetry` passes export pipeline and spool records through one attribute admission and redaction path, and `std/evals` online evaluation decides admission through one predicate under its lock. Behavior is unchanged.
- `std/limit.Limits` settles forwarded model usage at the served endpoint's price. Compose it outside `std.ModelChain` to meter the hedge winner.
- Chain validation accepts multiple `KindUser` steps without changing ordering rules.
- Online judge cost uses ledger pricing, including sandbox seconds and provider-tool calls. Judge retries stay immediate.

- `std.DefaultToolDefaults` and `Preset.ToolDefaults` expose the recommended tool construction policy: per-effect timeouts and the 64 KiB inline output cap, sourced from one immutable internal baseline that `NewTool` and `std/outputs.DefaultMaxOutput` also read. Explicit `WithTimeout` and positive `MaxOutput` values still win.
- `RequirePrompts` derives its field lookup from `chains.PromptFields`, so every declared field including `TitleInstruction` is accepted, and an unknown field name is refused with a distinct error naming the consumer and field.
- The examples lint leg enforces the example import boundary through `tools/examplelint`, wired into `task lint`: an example may import its own subpackages and `examples/testinfra`, and fails on root `internal` packages or another example's packages. Discovery is dynamic, so a new example cannot escape the check.
- `Explain` identifies retry-turn persistence separately from ordinary turn writes.
- `task spec:gate` defaults to milestone `M4`. It shares one producer with `task spec:coverage`, `tools/spec_legs.py`, over nineteen workspace legs with `-p 2`. A failed or missing leg fails the pipeline even when the consumer exits zero. `task adapters:verify` checks release-eligible modules and reports an incomplete sweep. CI installs CPython 3.12 before Python use.
- Full M4 verification provisions pinned Kafka, Temporal, and Zeebe instances. The live examples verify redelivery and duplicate-operation handling under background load.
- An eligible synchronous native child now drives the run and session that its sub-flow call boundary assigned instead of starting a root run. A recorded `MaxCost` `LimitWarning` from that child reaches the parent's live and replayed stream with `ChildRunID`, `ParentRunID` and `Depth`; every other child event, including the child's `Done`, stays on the child partition.

#### Breaking

- The minimum Go version rises from `1.27.1` to `1.27.4`. Upgrade the toolchain and CI image before upgrading gohan, or allow Go toolchain selection.
- `core.NewTool` requires `WithEffect`; omission fails construction with an error naming the tool. Effect-derived risk and an explicit `WithRisk` apply in either option order.
- Direct `Resume` no longer requires `ResumeReadyLister` on the checkpoints store. It requires `CheckpointResumer` and the runs store's `CheckpointRuns`; recovery still lists ready checkpoints.
- `Build` rejects a negative `WithStreamBuffer` value. Omitted, zero and positive values are unchanged.
- `std/hedge.WithLedger` is removed. Drop it from hedge setup; loser usage charges the run ledger from the call context at the served endpoint's price.
- Wire a grant store before using scoped approvals. A scoped resume without one fails; check it with `errors.Is(err, permission.ErrGrantRefused)` from either `core/permission` or `std/permission`.
- `types.KeySource` moves to `std/redact.KeySource` with the same method; `std/redact.New` takes the `redact` type.
- `core.ResumePreempted` is removed. `Conversation.Resume(ctx, token, Continue())` is the same call.
- `gohan.ValidateProviderKeys` is unexported. `Build` now validates the platform key of every registered model that implements `types.ProviderKeyValidator` against the `WithProviderKeys` source and fails naming the profile.

- A base flow with a private-read tool and a per-request untrusted exfiltration tool now fails conversation construction with `types.ErrTaintTrifecta`. Keep private-read work in a separate flow from requests with untrusted exfiltration tools.
- `Build` now resolves one effective `RunLimits` for every registered native and foreign flow, including definition-registered flows. Supply `WithLimitBaseline` or a valid named `WithLimits` entry for each flow. An all-zero named set without a baseline fails before defaults. Zero required fields inherit the baseline, then the documented defaults; zero `MaxCost`, `MaxSandboxSeconds` and `ConsumerStall` stay unbounded. `WithoutLimits()` omits the preset's limit middleware, limit chain step and baseline. Supply valid named limits for each flow or install an explicit baseline.
- `core/chains.Limits` and `core/chains.ToolLimits` are removed. The canon is `std/limit.Limits` and `std/limit.ToolLimits`, which presets already emitted; the ledger travels on the context (`chains.WithLimitsState`). The deleted pair refused counters, folded cache usage differently and nil-panicked without a ledger.
- A bare `gohan.Build` no longer installs automatic session titling, and `Stack.TitleProfile` no longer implies a generator. Compose `std.Defaults()`, a preset, or `WithTitleHook` to keep titles; `WithTitleProfile` still selects a profile. Core keeps the child lifecycle and the title is unchanged for preset-composed stacks.
- `types.ClassifyProviderError` is deprecated. Use the adapter's wire-code error mapping instead.
- `core.NewRequestHumanTool` is deprecated in favour of `std/flow.NewRequestHumanTool`; the core entry point stays for two v0 minors with identical behaviour.
- The assembly prefix cache publishes on a clean settle: a host that wires `WithCacheStore` calls `StablePrefix.CommitPrefixCache` when the run settles and `DropPrefixCache` on an uncertain, blocked, refused or truncated finish. `cache.Key` now refuses an absent principal or an empty scoped subject instead of sharing one key. For `ScopeUser`, provide a principal with both tenant and subject.

#### Added

- `stores.SessionLeaseProbe` adds an optional error-returning `SessionLease` inspection to `Runs`, implemented by memory and PostgreSQL runs without changing the frozen port.
- Property tests generated with `pgregory.net/rapid` v1.3.0, a test-only dependency of the root module: message block codec round trip, YAML subset parsers, flow definition front-ends, shared-state patches, pinned manifests and the token estimator. `FuzzParse` and `FuzzDecode` in `std/internal/yamlmini` seed the coverage-guided lane.
- `core/permission.ErrGrantRefused` identifies scoped approvals that produced no grant.
- `types.AssistantMessage` carries the `MessageID` assigned by `SessionLog.Append`, and `types.EventMeta` carries `ChildRunID` for nested-run attribution.
- `chains.Attempt`, `NewAttempt`, `WithAttempt` and `AttemptFrom` carry the served endpoint and metering state for one model attempt. `chains.UsageCost` exposes the ledger's usage pricing rule.
- `retry.Eligibility` and `retry.Eligible` share the chain error table across retry, fallback and breaker decisions. `std.WithEndpointChain` binds the fallback step to each endpoint's own pipeline.

- `gohan.WithLimitBaseline(types.RunLimits)` installs the baseline `Build` resolves per flow, and `Preset.Options()` now carries the preset's limits alongside its limit middleware, independent of option order. The resolved value governs the driver, run-scoped model and tool limit middleware (`chains.WithRunLimits`/`RunLimitsFrom`; standalone middleware keeps its configured value), `Explain`, tool scheduling and subflow budgets. The batch scheduler clamps to the resolved `MaxParallelTools` without widening a strategy or stack cap, and `Fork`/`MapReduce` default their wave cap to the run's `MaxParallelChildren` while sharing one run-tree admission gate across overlapping waves; an explicit `WithParallelism` only tightens and a bare recipe keeps its shared default of eight.
- `task spec:ledger` checks requirement provenance and the overview ledger. `task spec:coverage` and the spec gate now attribute each passing scenario to its package and full test path, reject an unapproved duplicate binding, reject stale or blanket exceptions, report full-tag lane candidates without a terminal pass as unexecuted, and derive the overview counts and exception list from the registry.
- Container tests run over rootless Podman with `TESTS_USE_PODMAN=true`: the Podman socket is resolved from `PODMAN_SOCKET`, then `$XDG_RUNTIME_DIR/podman/podman.sock`, then `/run/user/<uid>/podman/podman.sock`, and only still-empty `DOCKER_HOST` and `TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE` are pointed at it; a missing socket fails fast with the hint `systemctl --user enable --now podman.socket`, and Docker stays the default.
- `task adapters:verify` no longer promotes an adapter from a local tag. `adkgo`, `agui`, `anthropic`, `cel`, `docker`, `eino`, `httpapi`, `langfuse`, `lispico`, `openai`, `postgres` and `redis` stay pending with the missing root surface named: `adkgo` lacks `gohan.WithLimitBaseline` and `types.RunInfo.DefinitionVersion` at root `v0.2.0`, `docker` lacks `types.DeniedAddress`, and `eino` lacks `gohan.WithLimitBaseline` and the foreign-checkpoint refusal. An explicit `-mod` request for a pending or blocked module reports it unverified and exits nonzero, and a default sweep labels every skipped module and the overall result incomplete. `task api:check` allows additive methods on the package-qualified gohan `Conversation` and `Flow` handles while keeping ports, same-named non-handle interfaces, removals and signature or imported-type changes incompatible. `task test:race` gains the `adapter/redis` leg, and both PR performance workflows keep their gates and now bound every step.
- The five remaining catalog examples ship under `examples/`: `support-triage` proves idempotent consumption through journal fingerprints with confidence escalation and approval expiry under at-least-once delivery; `invoice-extraction` proves constrained and validate/repair structured output with read-back verification, the memory journal reserve/complete/replay contract and the `AwaitingBatch` suspension; its same-transaction join stays blocked until Postgres is reachable; `ops-agent` proves governed host commands beside untrusted deferred tools with per-principal scopes and audit reconstruction; `pr-review` proves a read-only review flow under `Strict` replay with a rubric judge and tolerance-band eval gates; `catalog-enrichment` proves `AwaitingBatch` suspension and batch admission under run limits with a frozen rollout flag and a live kill switch. Each example runs offline from fixtures and a scripted model through `task examples:test`, and `task examples:run` gains the five directories. `.github/workflows/live.yml` adds the scheduled live workflow with a daily cron and a manual dispatch and no pull-request or push trigger; its provider-live and live-engine legs stay blocked admissions that skip cleanly until a provider credential, a reachable engine endpoint or an official Jev API exists, and no live leg is recorded as passing.
- `task spec:types` checks normative port method sets against shipped interfaces: `tools/apicheck -dump-ports` prints the shipped sets, and the `## Port method sets` table in `docs/design/types.md` reports `match`, `not shipped` or `drift`. Drift exits nonzero, and an unclassifiable normative interface block line fails with `port parse:`. The task now requires the Go toolchain.
- `std/evals` carries the release pipeline: `Shadow` replays recorded cassettes or a scripted suite against a champion and a challenger release, with the challenger in `Shadow` mode, and reports one pairwise row per input carrying both release identities, score delta, tool-sequence diff, cost and latency; any caller transport is refused before a run starts. `ReleaseChecks` enumerates its checks from the `ReleaseManifest` computed by `Build`, requires pinned dependency and compatibility evidence per declared entry, denies the release on any failing, unscored or unrun check, and emits one durable decision whose identity survives a decode and re-emission.
- `std/evals` gates suite runs on a pinned dataset hash (`ShadowRun.DatasetHash`; `ErrDatasetPinned` refuses before any case runs), decides release candidates with the delta bands (`Gate`, `DefaultGate`), and imports a redacted production session into replayable cases (`Import`, `WithImportRedactor`).
- `std/evals` imports feedback-derived cases: `FromFeedback(store, sessionID, name)` reads the named `stores.FeedbackStore` entry and makes its redacted correction the expected output with `feedback:<name>` provenance, while `IncludeOperator()` admits `types.OriginOperator` turns that an import excludes by default, ending the trajectory at the last model turn before the handoff. `gohan.eval.score` registers the `flow`, `variant` and `judge` labels the release contract specifies.
- The native driver enforces the pinned model version: a served `Usage.ModelVersion` that differs from `Profile.Version` counts `gohan.model.version_drift`, and a `Caps.StrictVersion` profile fails the call `ClassVersionDrift` before the output commits, so the chain fails over instead of retrying that endpoint. A sub-flow tool derives its effect from the child flow's registered tools; `WithChildEffect` may only declare an equal or stronger effect, and tightening below the derived floor is a construction error.
- Core enforces the frozen shadow-run contract on native flows. `WithShadowMode` runs a conversation's runs in `Shadow`: read-only tools execute, idempotent and side-effect calls replay a completed primary-journal entry or fail with `ShadowSuppressed`, appends go to `<session>/shadow/<runID>`, the primary `SessionLog`, `Journal`, `AuditLog` and tree budget stay untouched, and a suspension finishes as `Done{Reason: ShadowSuspended}` without a checkpoint. `WithReleaseIdentity` carries `ReleaseID` and `Variant` (literal or the value of a named frozen rollout flag) onto run spans, `run.started` audit records, event metadata including `Done`, and `gohan.*` metrics; `gohan.shadow.runs` and `gohan.shadow.suppressed{tool}` count shadow activity.
- Structured output negotiates its decoding mechanism per profile. `std/flow` recipes carry the schema through `response_format` or a forced tool on a profile with `Caps.Constrained`, and otherwise offer one `gohan_respond` tool whose JSON arguments take the same validation and `ValidateRepair` loop before `ErrStructuredOutput`. `RecipeCall` reports the profile's capability so a recipe picks one path; `core/types.ValidateStrictSchema` rejects schemas no provider can represent (a `$ref`, nesting beyond depth 4, an enum beyond 50 values, an object without `additionalProperties: false` and an explicit `required`), failing `Build` for static flow options and the call with `ClassPermanent` before the first request for a dynamic schema.
- `std/flow` ships the composition recipes `Route` (decider-selected subflow with a `gohan.decide` span and a permanent unknown-route failure), `Pipeline` (sequential composition), `RAG` (governed ReadOnly retrieval guarded at `StageToolResult` and handed to the answer flow as a `SlotTurn` `ContextProvider`), `Judge` (one Extract-style call returning a score in `[0,1]` as a `types.Decider`), and `Refine` (bounded refinement refusing a nonpositive iteration cap); `chains.PromptSet` gains `Compaction` with the canonical `std.DefaultPrompts` instruction, `std/context` ships `PromptSummaries` over `SummaryModel`/`SummaryRequest` and the optional profile-specific `SummarizePolicySource` (`WithSummarizePolicySource`), where a nil policy source preserves caller-driven behavior and a nil summary source still refuses `Compact`.
- `std/skills` loads SKILL.md procedural knowledge under the tool controls: a byte-stable sorted catalog in the static prefix, `ReadOnly` `load_skill` bodies entering history as guarded, re-fetchable `skill/<name>` tool results, `read_skill_resource` with `OutputStore` overflow, trusted-only script execution through the sandbox tool set, description and body guards, required-tool validation at `Build` and pinned-hash drift disabling with `gohan.tool.manifest_drift{source="skill"}`, `Explain` and `AuditLog` load records, and the `gohan.skill.loaded`/`rejected`/`resource_reads` metrics. The filesystem source parses the restricted frontmatter subset through the shared `std/internal/yamlmini` reader and rejects unsupported input by name. `gohan.WithSkillSet` registers the catalog with `Build`; `gohan.ContextProvider` aliases `types.ContextProvider`.
- Versioned prompt references resolve at run start: `core/types.PromptSource` and `Prompt`, `gohan.PromptRef` on native and foreign flow definitions, and `WithPromptSource`, with `Build` refusing a reference beside literal instruction blocks, a nameless reference, or a reference without a source. `std/telemetry.NewPromptResolver` caches with a TTL, serves the stale entry during an outage, requires embedded fallback text counted once as `gohan.prompt.fallback{name, flow}`, and picks an A/B label by a sticky session hash or a configured `Decider` override. The resolved name and version land on the run span (`gohan.prompt.name`, `gohan.prompt.version`), the `run.started` audit record and resumed or recovered runs; the release manifest pins each reference binding.
- `task api:check` regenerates `adapter/httpapi/gen` from `api/gohan.yaml` in an isolated temporary directory with ogen v1.25.0 and fails on any missing, unexpected or divergent generated file, naming a divergent route; a missing document or a generation failure fails the gate too.
- `core/flowdef` carries the definition model — `call`, `do`, `for`, `fork`, `switch`, `try`, `wait`, `listen`, `set`, `raise`, each with `input`/`output` expressions over a run-scoped `Data` — its canonical JSON form, structural validation, and the `Lang`, `ExprLang`, `Program` and `DefinitionParser` ports. `std/flowdef` parses canonical JSON and the restricted YAML subset shared with `std/internal/yamlmini` (nested block mappings and sequences, quoted and typed scalars; anchors, aliases, tags, merge keys, flow collections and block scalars rejected by line), and refuses an unknown key instead of dropping it. `std/flow.Compile` lowers a validated definition onto the shipped recipes and returns it as one `gohan.Flow` over the run data; `flow.Compiler()` supplies the turn-granularity `flowdef` runtime that `Build` registers, so `Conversation`, checkpoints and resume serve a definition. `Build` admits definitions through `WithDefinitions` (parsed, or a parser with source bytes), resolves every call against the admitted definitions, the tools the registered native and foreign flows declare, and the configured model profiles, compares adjacent `In`/`Out` schemas for canonical equality, refuses an `ExprLang` lacking `Deterministic + StepLimit` and the script role with `ErrLangNotAdmitted`, pins each run to its definition version inside the checkpoint (refusing an unregistered pinned version with `ErrCheckpointIncompatible`), hashes every admitted `name@version` into the release manifest, and serves definitions through `Conversation`. A `call` step declaring approval forces `Ask` ahead of grants and deciders and names the definition and step in the `ApprovalRequest`; `Explain` prints the canonical definition and its version.


#### Removed

- The unused duplicate turn loop is removed. Turn-loop contract tests use the production lifecycle.
- The stray root `yield` status file and the superseded `docs/gohan-spec.md` monolith copy. `docs/archive/gohan-spec-v0.13.md` remains the historical copy.

#### Fixed

- Online evaluation no longer strands queued jobs when the last worker exits concurrently with a new admission.
- `std/state.Patch` emits one `replace` when a member changes from an object to a non-object value, from an array or scalar to an object, or from null to an empty object. AG-UI patches include an explicit JSON `null` for `add` and `replace` when the value is null.
- The YAML flow definition front-end preserves quoted ` #` in sequence mappings and no longer misreads a colon after an escaped quote as a mapping delimiter.
- Breaker and fallback share one failover classification table in `std/route`; behavior is unchanged — rate-limited, transient and version-drift errors fail over, and every other class surfaces. `ModelError.Retryable` is documented as rate-limited/transient only, distinct from both the failover table and `std/retry`'s same-endpoint policy.
- Published documentation matches the tree: adapter inventory and root pins, OpenAPI adapter status, the executable quickstart smoke path, the ADR inventory, and the retired local `v1.0.0` changelog draft without a fabricated release link.
- Governed execution errors report `Failed` consistently in history, journal, event and span.
- Recipe primary and successor streams receive the same first-chunk and idle supervision.
- Presets enforce `MaxInFlight` per provider attempt and report `gohan.model.inflight` and `gohan.model.queue_wait` per profile.
- `Explain` uses a side-effect-free sample preview and reports unavailable samples when a flow has no safe preview.
- Provider and partial-append failures retain both causes without masking the failed write.
- Truncation and structured-output retry turns preserve attempt counts and allowance across recovery.
- A journalled `max_tokens` model response is re-decided on replay instead of executing its truncated calls; a legacy entry without a recorded finish replays unchanged.
- Memory and PostgreSQL checkpoint stores no longer interpolate resume tokens into consume errors and preserve their sentinels.
- Registered native flows recover without an explicit `WithRecoveryRuntime`; an explicit runtime still takes precedence.
- Recovery delivers a consumed chained decision to the child and settles the parent with the child outcome instead of the raw decision.
- A failed run no longer starves the rest of a recovery sweep, and non-race reclaim and resume-lease failures are reported.
- Shadow cancellation signals the shadow run without waiting on the primary session lease.
- A `StageToolResult` guard block now steers the run: `*types.GuardBlockedError` is a control error, so the conversation emits `GuardBlocked` and `Done(guard_blocked)` instead of demoting the block to an unexecuted tool error.
- A nested sub-flow derives its wall clock from the calling flow's inherited budget, and a resumed level is enforced under its recorded budget, so a depth-2 child can no longer outlive the budget its parent holds.
- An approval verdict must come from a decided resume input; a bare continuation on an approval checkpoint suspends again instead of releasing the call, and a standing grant no longer widens a decider's deny-class verdict.
- A failed tool call no longer journals a success: the entry stays reserved for `Verify`. Tool panics become permanent failures instead of ending the process, and settled results plus `not_executed` results close an aborted batch.
- A settled approval ask replays its prepaid slot instead of charging the run again, so the admitted total matches the calls actually made.
- The spool rollback no longer zero-extends a freshly rolled segment, recovery retires orphan compaction files and repairs a torn tail, and state is persisted before compaction unlinks originals.
- Taint matches a secret embedded in a longer payload, overlapping redaction spans are fully covered, and a partially buffered retry no longer hides a first chunk.
- The default entity detector no longer rewrites a digit run inside a hexadecimal token, so redaction leaves a content-addressed output ref intact and the store pages it under the ref the tool result reported.

### Integrations (separate modules)

These changes are not included in the root module release. Verify and publish each integration independently.

#### Breaking

- `einoflow.FromRunnable` and `adkflow.FromWorkflow` no longer take the stack argument. Both require a principal at `Invoke` and refuse with `ErrNoPrincipal` before any node executes.
- `anthropic.Config` gains `KeySource`; `APIKey` stays as a deprecated single-key source and a missing credential now fails construction instead of sending an unauthenticated request. The default client refuses redirects and carries a timeout.
- OpenAI no longer writes `Options.Priority` into `extra_body`. A nonzero priority now requires `openai.Config.PriorityField`, and an unset, adapter-owned or `Extra`-colliding field fails the call before transport.

#### Added and changed

- An `adapter/cel` module implements the default `ExprLang` over `cel-go v0.33.2` and declares exactly `Deterministic|StepLimit|TypeCheck`: `Compile` binds the declared `ExprEnv` variables, refuses an undeclared name or function and refuses a declared host function, so a definition expression cannot reach a tool, a model, a flow or `suspend`; `Cost()` derives from the compiled AST's static cost estimate and constant footprint; `Eval` enforces `ExprBudget` through the language's cost limit and deadline, and an exhausted budget fails `Permanent`. `gohan.WithExprBudget` and `flow.WithExprBudget` carry the budget, and the definition Build stage rejects an expression whose cost estimate exceeds it.
- An `adapter/lispico` module implements the second definition front-end and a restricted `ExprLang` over the `go-lispico v0.18.0` pin, declaring exactly `Deterministic|StepLimit`: the front-end parses the ten-verb s-expression form into the identical canonical `flowdef.Definition` the JSON/YAML front-end produces, and the expression language compiles over a fail-closed empty-base dialect with no host bindings, refusing undeclared names and any host function at Build; `Cost()` derives from the parsed form's node count and literal footprint, `ExprBudget.Steps` and `Bytes` map onto go-lispico's evaluation resource limits with `Duration` as the deadline, and an exhausted budget fails `Permanent`.
- An `adapter/jev` module implements the decider contract: the state is marshalled into the request envelope, the answer type's schema is derived once at construction and sent with it, and the returned probability in `[0, 1]` becomes `Decision.Confidence`; every non-answer fails closed with a typed sentinel error — transport failure or non-success status, malformed body, a value that misses the schema or fails to decode, and a missing, non-numeric or out-of-range probability, with construction failures reported on every call without a provider call. A consultation records the `gohan.decide` span naming the decider and the consulting step. The live Jev transport stays blocked because no official API documentation, endpoint or client exists; the provider call sits behind one client seam, and both scenarios are proven offline from cassette-shaped wire fixtures.
- An `adapter/openfeature` module bridges the OpenFeature Go SDK to the flags port and exposes provider freshness instead of the SDK's silent defaults: `FromDefault` follows the evaluation reason rather than value equality, a provider-evaluated default keeps the adapter's observation instant and still suspends live control, and an SDK fallback is reported as defaulted with a zero evaluation instant, so a live emergency control suspends with `AwaitingControl` and denies only after the control wait. Frozen run snapshots are never replaced by an outage.
- An `adapter/redis` module carries the cross-process store slice on Redis: a shared quota pool limiter per pool name with class admission and the `pool/day` breaker, and one shared `EventLog` on Redis streams with retained records in the record envelope.
- `postgres.Build` wires the adapter's store set for a declared environment and refuses `WithAutoMigrate` when `CostTags.Environment` is `production`, before any connection opens.
- An `adapter/mcp` module binds the 2026-07-28 MCP revision in both directions. The client imports server tools as deferred, untrusted tools whose effect annotations may only lower the wiring cap, refreshes the catalog on `ttlMs` and disables a tool whose pinned description or spec hash changed. The server exposes one flow per MCP tool, surfaces approval and structured-input suspensions as `input_required` replies carrying the resume token, resumes statelessly from that token, and reports every other suspension as a Tasks status instead of a protocol error.
- `gohan-postgres migrate` and `gohan-postgres maintain` drive the adapter's migration and maintenance entry points offline. `Maintain` creates the rolling daily window for partitioned journal, audit and event tables, drops aged partitions instead of deleting rows, and reaps dead runs in bounded `SKIP LOCKED` batches. Expand-before-contract gating uses `MigrateOptions.MinReaderVersion` and `ErrContractMigrationBlocked`; `storetest.Migrations` and `storetest.Bloat` prove migration equivalence and bound reserve latency and dead tuples.
- Postgres session history moves to ordered rows in staged releases. Migration 00010 adds `session_message`, per-session backfill progress and a cutover barrier while leaving the legacy `history` column readable by old binaries; bridge writes maintain both representations under the session lock. `gohan-postgres history-backfill`, `history-reconcile`, `history-cutover` and `history-reconstruct` drive the resumable operator transition, and `SessionLog` gains `WithHistoryRows`/`WithRowOnlyWrites` so a row-only append writes only the new envelopes and metadata. Purge selects candidates from `LastActivity` and metadata without reading history, locks and rechecks eligibility before deletion, and metadata and listing reads no longer decode history. The migrator refuses new files without a goose Up marker and refuses any change to the pinned historical 00003 bytes; the retirement migration is staged outside the embedded head and carries a reader-floor marker. ADR-0213 records the release barriers and downgrade procedure.
- An `adapter/langfuse` module implements the prompt-management HTTP API as `PromptSource` (text and chat prompts under a label), a `SkillSource` whose every remote skill stays untrusted, dataset items as `[]evals.Case`, and evaluation export through the shipped `types.RecordSink` accepting `types.SignalEval` as `score-create` ingestion events with no new sink or record shape; per-record outcomes follow the 207 acceptance body.
- An `adapter/agui` module serves a gohan conversation to browsers and apps over SSE and WebSocket with adapter-owned AG-UI wire types and identical event JSON on both transports. `types.AssistantMessage` gains `MessageID`, equal to the ID `SessionLog.Append` assigned, and `EventMeta` gains `ChildRunID` for nested-run attribution. Frontend tools register per request through `NewNativeConversationWithTools` as `ReadOnly`/`Untrusted` tools that suspend `AwaitingTool`; interrupts map to `RUN_FINISHED{outcome: interrupt}`, a consumed token to `RUN_ERROR{code: "token"}`, a guard rejection to `RUN_ERROR{code: "guard"}`, and `ErrSessionForbidden` to its problem code and title. SSE exposes `Seq` as `id:` and reconnection replays from `EventLog` before live events; regeneration and editing fork at the last common message with `Continue` or `Send`.
- An HTTP API adapter generated from the `api/gohan.yaml` document with ogen v1.25.0 in `adapter/httpapi`: an authenticated transport, SSE reattachment after a disconnect, `application/problem+json` error responses and `/healthz` plus `/readyz` endpoints.

#### Fixed

- `postgres.Build` wires the run-info source into the runs and checkpoint stores, so a tenant is never stamped empty and the operation-id index cannot alias another tenant's run.
- OpenAI refuses unresolved image, audio and file blocks, and Anthropic refuses unresolved image and file blocks, with `ClassPermanent` before transport instead of silently encoding nothing.
- Both providers report dropped `CacheBreak` counts through `gohan.cache.breakpoints_dropped`, with OpenAI keeping its log record.
- `httpapi` answers a wrapped `ErrAuthUnavailable` with a fixed 503 problem and keeps unclassified authenticator errors at `401 gohan.no_principal`, calling no stack method in either case.

## [0.3.0] - 2026-11-15

### Added

- `task adapters:verify` and CI release verification run full adapter conformance and check isolated published dependencies without tagging or publishing.
- Portable telemetry export records, destination and sink ports, optional lifecycle and gauge interfaces, and bounded diagnostics in `core/types`.
- Bounded per-destination telemetry delivery, admission policy and outcome handling in `std/telemetry`.
- An owned `adapter/otel` export pipeline, gauge support and diagnostics for rejected instruments; caller-provided providers remain borrowed.
- An opt-in durable local telemetry spool in `std/telemetry` with sync-before-acknowledgement appends, restart replay, per-destination cursors, corruption recovery, capacity and erasure guarantees; `adapter/otel` integrates through `SpoolSink`.
- Bounded online evaluation in `std/evals` admits work without waiting for judges, with queue, worker, deadline, retry and token/cost budget limits.
- Explicit unscored evaluation outcomes never pass required gates; provenance records can export through the durable telemetry spool with stable identities across replay.
- A judge calibration gate in `std/evals` checks versioned human-labelled sets and per-class criteria before model-backed judge activation.
- An `adapter/adkgo` runtime backend for `google.golang.org/adk/v2`: turn-granularity stepping, message and tool bridges, graph admission with a governed-component audit, and declared `Replay` fallback for capabilities the backend does not carry. Conformance runs beside `native` and `eino`.
- `Stack.FlowAsTool` exposes a sub-flow as a tool and derives its budget at the call boundary: wall clock and cost share come from what the parent has left, a depth or declared wall clock the parent cannot carry refuses before the child starts, and the child's spend charges the tree. The derived budget travels as `types.RunBudget`.
- `std/flow` ships `Fork` and `MapReduce`: results keyed to input positions regardless of completion order, `FailFast` and `Collect` with `*PartialError` naming failed positions, and one concurrency cap per wave.
- An optional `stores.RunCostRecorder` surface records a run's spend on its own row, so a sub-flow's cost is readable without widening the `Runs` port.
- A sub-flow suspension chains through every level: the child's token lands in the parent's `Checkpoint.Child`, each level returns its own `*SuspendError` with the same reason and payload, and `Resume` consumes one token per level and drives the level below. A chained approval keeps the child's approval request instead of rebuilding one from the sub-flow call.

### Changed

- Five adapters and `adapter/adkgo` require the published root `v0.2.0`; `adapter/otel` requires `v0.3.0` for the telemetry export contracts.
- API comparison uses separate module-aware `go/types` graphs and corrects the verified historical OTel baseline in a temporary copy.
- Temporal travel and research report examples wire the optional checkpoint-runs surface for resume and recovery.

- Docker snapshot publication returns immutable image IDs, while labelled legacy tagged references remain readable and removable.
- The Docker allowlist test uses controlled peers instead of public DNS.

- External `Resume` requires the optional `stores.CheckpointRuns` run-store surface; custom stores without it return `ErrCheckpointIncompatible` without consuming the token.
- The recommended policy values `Build` applies moved to `std`, which owns them as `std.SunsetNoticeWindow`, `std.LatencyTimeouts`, `std.ControlWait` and `std.StreamBuffer`. Each value is unchanged and `core` keeps a mirrored default with the same value, so no caller has to pass an option; a parity test fails the moment one side drifts.
- The cache outcome seam is canonical in `core/chains` (`chains.ExtraKey`, `chains.Outcome`, `chains.Mark`, `chains.OutcomeOf`). `std/cache` re-exports the four names, so existing importers compile and behave unchanged.

### Fixed

- Stream, shutdown and benchmark tests handle iterator errors instead of silently discarding them.

- Docker network policy is established by a trusted namespace anchor before workload startup, without granting workloads network administration authority.
- Failed Docker sandbox setup cleans up created workloads, anchors and private networks, with retryable errors if cleanup fails.
- `DenyPrivate` now refuses resolved destinations in the shared-address range `100.64.0.0/10` before dialing; the exact literal allow exception is retained.
- Proxied egress routes are pinned to the client-validated destination: supported `http` and `https` proxies connect to the checked address, proxy DNS can no longer substitute a denied destination, separate proxy and destination TLS authorities are preserved, and unsupported proxy modes fail before dispatch with `ErrEgressProxyUnsupported`. This routing correction supersedes the earlier response-lifetime repair, which recorded proxy and checked-dial behaviour as unchanged; that claim held for the lifetime fix alone and did not cover proxy-destination selection.

- Anthropic completes tool blocks by content-block index, emits identity-only argument previews, rejects malformed explicit completions as protocol errors, reports unclosed tool blocks with the `max_tokens` truncation terminal, and ends decoding permanently after any terminal error.
- OpenAI stream termination preserves terminal reasons, reports usage once, stops callbacks after consumer rejection, handles missing cache details and reports cancellation exactly once on every shape, including silent reads, final frames and mid-chunk exits; forced-schema turns never complete wire tool calls.
- The Eino foreign runtime installs call-ID middleware so backend identity reaches governed admission, permission and journal operations, and admits one assistant message's tool calls in model order, so durable admissions no longer collide on the session version.
- The `einoflow` graph collector no longer folds argument previews into executable calls.
- Shipped provider fixtures now carry real wire boundaries, and both provider packages run the legacy conformance suite again.
- Recovered runs record their redacted event tail for `Attach`, including the terminal boundary.
- A failed terminal store write surfaces an error instead of emitting `Done`.
- Admitted tool calls retain their cumulative budget across resume and recovery; prepaid pending calls are not charged twice.
- Recovery discovery excludes obsolete or expired checkpoints and non-preempted suspensions before applying limits; memory checkpoint discovery requires a bound run store.
- Session lease acquisition refuses competing live runs, and reclaim accepts only expired running or resuming runs. Checkpoint TTL is configured independently of the lease, with explicit expiry preserved.
- PostgreSQL uses database time for lease, checkpoint, recovery discovery, workspace-owner and notice-claim operations instead of the process clock.
- Ordinary approval receipts authorize only their recorded call and complete arguments, not later calls in the same session.
- Resume revalidates current approval policy and recorded quorum votes before execution, leaving the token pending when a decision is refused.
- Approval and journal fingerprints use exact numeric canonicalization and the `exact-v1:` format; legacy rounded scoped grants require renewal, and legacy unresolved journal entries require exact full-argument proof before reuse.
- The host command runner advertises and uses one effective effect: `exec.WithEffect` takes precedence, followed by a nonzero declaration and the `SideEffect` default.
- Journaled tool calls receive the reserved downstream idempotency key on initial execution as well as replay.
- `ExcludeFields` also clears excluded arguments during typed decoding, including nested fields, so supplied identity values do not reach the tool function.

- `core` no longer imports `std`: the cache key seam it used now lives in `core/chains`, and the depguard rules that were meant to hold the line match the real import paths (the `std/**` prefix never matched, and the shared root allow admitted `adapter/*`).

## [1.0.0] - 2026-10-12 (retired local draft, never published)

### Breaking

- `stores.Lease` carries a `Generation` ownership token, and `Heartbeat`, `Finish`, `Suspend` and `Drain` refuse a stale generation with `ErrRunNotActive`: a driver that lost its lease can no longer mutate the run a reclaimer owns. Store implementations mint a new generation on `Start`, `Resuming` and `Reclaim`.
- `stores.Checkpoint` carries `RunID`, and checkpoint data is a versioned envelope. A legacy raw state is still read for the non-approval suspensions that carry a persisted run identity; an approval suspension written by an older build is refused with `ErrCheckpointIncompatible`, because a raw state cannot prove the request it approved.
- A checkpoints implementation that serves approvals must supply the optional `Peek`, `ConsumeIf`, `UpdatePending` and `ResumeReady` surfaces. A conversation configured for approvals refuses to run against a store without them instead of consuming a token unconditionally.
- A conversation that accepts approvals must be built with an approval policy source (`WithConversationApprovalPolicy`, with `std/permission.PolicySource` as the default) and a tool-spec lookup (`WithConversationToolSpecs`). Without them an approval decision is refused rather than granted, and a suspension that cannot resolve the pending call's declaration fails closed instead of persisting an incomplete approval.
- The `Message.Meta` key `gohan.approval` is reserved for the harness's approval receipt; a caller appending it is refused, and the previous approved arguments for a request are read from that receipt instead of from the journal.
- A session-owner exception no longer bypasses the `RiskHigh` approval scope.
- `std.Preset.PromptMiddleware` is removed: a preset declares its prompt set through `gohan.WithPrompts`, and a model chain takes the renderer as `std.PromptMiddleware(promptSet)` (`std/prompts.go`).
- `runtime.ErrBatchOverrun` is removed and moved to `types.ErrBatchOverrun`, so `core/chains` no longer depends on `core/runtime`; callers importing the sentinel from `runtime` must switch to `types`.
- `gohan.FlowFunc` gained a variadic `...FlowOption` tail (`gohan.AllowAnonymousFlow` and friends). Existing positional call sites still compile; wrappers that pin the exact function type do not.
- `std/flow.Extract` and `std/flow.Classify` now take the resolved `*gohan.Stack` and a profile name instead of a `types.Model`: `Extract[Out](stack, "cheap", opts...)` and `Classify[L](stack, "cheap", labels, opts...)`.
- The `chains.Explanation`, `runtime.AgentRun` and `runtime.Batch` structs gained fields (`Explanation`: `Fallback`, `Granularity`, `Limits`, `Sample`, `Strategies`, `ToolSteps`; `AgentRun`: `ModelEffect`, `BatchEffect`; `Batch`: `Scheduler`). Unkeyed composite literals over these types break; keyed literals are unaffected.
- `chains.ToolInfo` gained an `Egress` field (`*types.EgressPolicy`): `Explain` renders each tool's declared network policy, `nil` for an undeclared policy and non-nil zero for deny-all. Unkeyed composite literals over `ToolInfo` break; keyed literals are unaffected.
- The example-local shapes `examples/excursions.Trip` and `examples/temporal-travel`'s `(*LiveFlags).Snapshot` changed with the governed path; code copying those examples updates with them.
- `Build` fails when a model profile's `Sunset` falls inside the notice window — 30 days by default, set with `gohan.WithSunsetNoticeWindow`. A flow pinned to a retiring model no longer builds and fails later at the provider instead: migrate the flow to the profile's declared `Successor` before the sunset, or pass `gohan.WithSunsetWarnOnly` to downgrade the failure to a warning while the migration is staged. `Build` also refuses a flow's static model options the declared successor's `Caps` cannot express, and a deprecated model call is never silent: it routes to the successor or returns `*types.ModelError{Class: types.ClassDeprecated}` with no fallback assistant message.
- `stores.SessionMeta` and `stores.SessionPatch` carry a `Handoff` field (`types.HandoffContext`) for the human-handoff lane. Unkeyed composite literals over those types break; keyed literals are unaffected.

- The grant contract is declared by `core/permission`: `permission.Grant` (tool, fingerprint, subject, approver, expiry) and `permission.GrantStore` moved there, and `std/permission` keeps the implementation and the policy — `MemoryGrantStore`, `MaxGrantTTL`, `ApproveGrant`, `HasGrant`, `GrantedByScope` and `ErrGrantRefused` (ADR-0162). An approval store or a grant store wired from `core` must satisfy the core-declared interface; `core` and `core/permission` import no `std` package and declare no grant TTL of their own.
- `exec.DefaultMaxOutput` and `sandbox.DefaultMaxOutput` are removed: the per-stream inline cap default is `outputs.DefaultMaxOutput` (64 KiB), the one source every tool, the sandbox spiller and `web_fetch` resolve. Code referring to either removed constant switches to `outputs.DefaultMaxOutput`; there is no alias.

### Fixed

- One send emits exactly one terminal event and persists the assistant reply: the reply was delivered both as an event and through the sink, and a turn that ended on a tool batch never appended its final message, so the next turn and the next caller saw an assistant turn that was gone.
- `Resume` keeps the calls it was waiting on, replays the batch from the checkpointed decision rather than the pre-decision per-run scope, and reports the run's outcome: a resumed batch used to restart from the state before the decision, so no call ran, no result landed in history, and the run completed with nothing completed.
- `Resume` authorizes before it consumes: it checks the transport principal against the session owner, the approval policy and the request's eligibility, and leaves the token pending when it refuses. It no longer continues a run under the originator's identity without that check.
- Resume, crash recovery and preempted recovery run one lifecycle: a resumed run takes a lease, starts a heartbeat, persists a new checkpoint when it suspends again, and reaches a terminal transition before the terminal event is delivered.
- The lease heartbeat runs in production, so a long step or a blocked consumer no longer lets the lease expire, and a lost lease ends the run instead of finishing under it.
- An event that cannot be recorded ends the stream with a single terminal error instead of being delivered first.
- A failed run reports one terminal indication: one recorded `TerminalError` and one `(nil, error)` tuple, never a `Done` beside them, and the payload carries the `Seq` a reattaching client resumes from. A reattaching client stops at the run's boundary — after a `Done`, a `Suspended` event or a failure terminal — instead of being handed records beyond it.
- `Attach` refuses a replay cursor older than the event log's retained window with `ErrStaleCursor` and reports the oldest retained sequence, instead of serving a run's history as if nothing had been evicted.
- A run executes on a harness-owned worker and the consumer's iterator only reads what the worker already produced, so a consumer that stops taking events never stops the run and event order no longer depends on how fast the consumer reads.
- A model call hands chunks to the consumer through a bounded FIFO (`DefaultStreamBuffer`, 64 chunks): a provider that produces faster than the consumer reads blocks on its next read instead of racing ahead, and no chunk is dropped or reordered. The idle clock measures provider reads only, a terminal provider error does not wait behind queued chunks, and every blocked read is counted under `gohan.stream.buffer_full`.
- A consumer that takes no event for `RunLimits.ConsumerStall` no longer hangs the run. The default action preempts it: the drive stops at its next safe point, the run is suspended `Preempted` and the client resumes with `Resume(token, Continue())`. `gohan.OnStall(gohan.StallDetach)` continues the run under a harness-owned context, keeping the run's identity, lease and accounting, and the client reattaches through `Attach` from its last `Seq`; a detached run with no event log is refused at construction. Both actions are counted under `gohan.stream.consumer_stalled`.
- `Send` acquires the run lease before it appends the input, so a refused send leaves the history unchanged, and a duplicate operation reattaches to its recorded run.
- Every call of a turn is gated before any call executes, and a suspending call no longer drops the calls decided after it.
- A recorded approval is honored on the next drive: a call a run was already granted runs on resume and on recovery instead of being asked again.
- A resumed or recovered drive runs with the run's own identity, so the tool gate's scope check sees the real run instead of a fresh one; restoring that identity fails closed when the checkpoint's originator carries no scope, and a `Resume` that is offered a request its caller already approved is refused with `ErrApproverNotEligible`.
- `ModelStream` joins its provider and buffer helpers before the iterator returns, so an early consumer break releases provider resources synchronously.
- The memory event log is a ring: a saturated append overwrites one slot instead of copying its capacity.
- Session metadata reads require a principal of the owner's tenant, and a hold update applies only after its audit record is written.
- Metric labels are enforced at emission as well as at registration: an unregistered metric is not exported, an unregistered label is dropped, and `session_id`, `run_id`, `subject` and `approver` never reach a sink; `WithTenantLabel()` admits `tenant`.
- The governed seams emit the model, tool, guard and decider spans the contract requires, and count unknown tools and rejected arguments.
- The performance gate requires every gated benchmark and its raw comparator, enforces the frozen absolute budgets on the reference runner, and caches a verdict by the full measurement identity, so an advisory pass can no longer satisfy a strict run.
- The tool-chain benchmark no longer exhausts its own run budget.
- The leak check compares goroutine identities, so an unrelated goroutine exiting cannot cancel a detected leak.
- `adapter/otel` requires the published root version instead of a placeholder with a local replace directive.
- `Send` and `Continue` mint a collision-resistant run id, so two conversations over one store no longer overwrite each other's run row or mix their event streams.
- `Cancel` authorizes the caller against the session owner before it signals, as every other session-mutating seam does.
- A steer is persisted before it is acknowledged: `SteerApplied` follows a successful append, and the advanced history version reaches the next step.
- `Resume` records its events through the same relay as the initial stream, so a resumed run can be reattached and reports terminal completion.
- Recovery restores the run's own authority — the checkpoint originator, else the session owner — and refuses to execute without one; a credential failure fails the run instead of continuing under the reaper's identity.
- A recovered run can suspend again: it is driven with the same lifecycle wiring and checkpoint save path as a fresh run.
- A consumed preempted checkpoint whose client died before resuming is recovered (ADR-0146).
- The assembly prefix memo applies only to an unfiltered build, so a per-turn tool filter is always evaluated and two filters from one factory can no longer share a cached request.
- The scenario coverage gate counts only executed passing subtests: a skipped or failed test no longer satisfies its scenario.
- The API comparison ignores a parameter rename while still reporting type, arity, variadic, result and method-set changes.
- A native batch that asks for approval settles one ask at a time: each checkpoint carries exactly one active request, an approval, rejection or edit touches only the head of the durable ask queue, and no model call or tool reservation runs between asks. A queued fingerprint identical to an already-approved one still requires its own approval.
- Results of calls already settled before an approval suspension survive the resume and the recovery: a mixed batch (allowed, denied, asked) keeps its completed results in history, and the final settlement appends only the results not already persisted, never a duplicate assistant call or result.
- Turn accounting is authoritative: `State.Turn` counts one increment per permitted model call across resume and recovery, `MaxTurns` stops the run before the next model phase with one `Done{StopLimit}`, and a native batch overrun translates to `types.LimitExceededError` at the run boundary while low-level callers keep `types.ErrBatchOverrun`.
- A run recovered in `Running` state reconstructs its phase from durable history — the latest assistant tool turn minus the recorded results — instead of failing to decode an empty backend, and replays without appending the same assistant calls or results twice; uncommitted read-only work may repeat, as documented.
- Recovery refuses to execute when the checkpoint originator or stored session owner cannot be resolved: it fails the run through the abandon path instead of continuing under the ambient reaper's principal or credentials.
- The assembler receives the resolved configuration — the registered instruction, profile, schemas, actual run identity and history — instead of only history, and the tool `Step.Applies` predicate is evaluated against that resolved spec snapshot before middleware execution, so execution and `Explain` agree.
- A run reports its charged cost: the ledger is bound before the lifecycle is constructed for `Send`, `Continue` and resume, so the initial `Done.Cost` includes what the run actually spent.
- Stream delivery uses one bounded handoff between the run worker and the consumer, so a fast producer can no longer queue an unbounded backlog; explicit abandonment wakes blocked empty/full waits even when `ConsumerStall` is zero, and a detached run stops retaining undelivered output while it keeps recording.
- Stall detection arms only while a consumer callback is outstanding: a slow producer or a silent tool no longer preempts a draining consumer, and the deadline measures waiting-for-output as zero stall time.
- A resumed run executes on the same private worker as an initial run — with the resolved `ConsumerStall` limit, the restored ledger bound before the lifecycle starts, and a post-acquisition preparation failure releasing the lease — and reports one durable failure terminal plus one live error tuple instead of failing silently.
- `Attach` catches up across conversation instances over shared stores: a local waiter notification remains the fast path, and a replay poll observes another conversation writer's live records so an ordered tail arrives without duplicates.
- The wrapped event ring expires in logical ring order: a saturated expiry preserves the retained payloads and their replay sequence instead of overwriting unread slots, keeps the per-run next sequence, and still refuses a stale cursor.
- Untrusted ingress refuses the reserved `gohan.approval` metadata before any session append, control-human append, mailbox signal or operator mutation, and a shaped receipt without approvers grants nothing.
- `Send` and `Continue` install the minted run identity — run id, session, flow, mode, principal — into the run record and the execution context before the run starts, so scope checks and journal keys never see an absent identity, and an ambient `RunInfo` cannot override the acquired run.
- Resolution copies the resolved definition slices (`Tools`, `ToolChain`, `ModelChain`) instead of handing out caller-owned backing arrays, so a caller mutating a definition after registration cannot change execution.
- A sub-flow invoked as its parent's tool no longer inherits the caller's idempotency key or approval, and a detached drive re-issues its credential for the copied principal instead of reusing the caller's token.
- Native replies carry the model origin, matching the function-flow path.
- Tool output storage is one ordered boundary: sanitize, resolve the effective cap, store what exceeds it, then render the excerpt and its marker (`outputs.StoreOutput`). Sanitization runs before the cap check, before `OutputStore.Put` and before the excerpt, so no raw byte reaches the store; a second pass over already-redacted bytes counts no leak twice; a body over the cap with no store wired returns a bounded excerpt naming the dropped bytes instead of the whole body; and `web_fetch` bounds the rendered text — status line plus body — so the status prefix cannot push inline content past the tool's cap.
- The HTTP egress response lifetime follows the body: the policy time limit is released by the response's release closure instead of the request return path, every early refusal releases it, `Close` is idempotent and a terminal read releases before the caller closes, and the per-request transport's idle connections are closed on release. Rebinding, redirect, proxy and checked-dial behaviour is unchanged.
- Postgres store contracts: migration `00005_output_claims.sql` makes output ownership per session claim with a legacy tenant/subject claim fallback, so a shared ref survives erasing one session and the last claim removes the bytes; session listing selects its membership and filters in SQL and paginates over a materialized, owner-scoped, `LeaseTTL`-expiring cursor instead of a bare `session_id`; `Journal.Reserve` and `ReserveTx` insert first under a unique constraint instead of checking then writing; `Runs.Start` serializes a non-empty operation id across sessions; `Runs.RunForSession` finds the live run for a session so `ActiveRun`, `Cancel` and `Steer` reach a cross-pod run; notice claiming locks the rows it claims; and deleting a session drops its dependents in one transaction.

### Added

- Governed native construction: `WithNativeAgent(NativeSpec)` registers a flow definition with `Build`, and `NewNativeConversation(stack, name, opts…)` returns a `Conversation` built from the resolved configuration. A service writes a definition instead of passing a runtime and a stepper; `Build` resolves each definition once and refuses an invalid one before any provider call, and the constructor refuses an unregistered name before any invocation. The definition carries the model profile, instruction, tools, assembler, both chains, the run limits and the flow's own tool decider.
- `Explain` projects that same resolved configuration — profile, strategy plan, both chains' steps, tools, prompt set, limits and release — with zero provider calls and no run budget spent, from a flow name or a handle.
- Per-run accounting: each run carries its own ledger, reached from the run's invocation context, with the executable limit policy in `std/limit`. Reaching the turn or tool-call ceiling stops the run at its effect boundary with `Done{StopLimit}`, while a cost overrun or an expired wall clock aborts it.
- `AllowAnonymous()`, a build option for unowned function-flow invocation; it invents no tenant and grants no access to an owned session.
- Every shipped example builds its governed native path: all five example packages register a flow with `WithNativeAgent`, construct the handle with `NewNativeConversation` and drive it offline against the memory stores, with the excursions flow carrying its own decider so a denied booking executes nothing and its ordered `not_executed` result reaches the persisted history.
- `task spec:gate` runs the scenario coverage gate over every module in the workspace, and `task spec` regenerates the type index before it.
- Session titles: after a session's first completed run, a governed child run titles the exchange and writes the result through the session index. A rename always wins, a session is titled at most once, and a fork inherits the parent's title marked as edited.
- The human-handoff lane: the `request_human` tool ends a run as a terminal `Done{StopHandedOff}` carrying a `HandoffContext` — never a suspension — and `TakeOver`, `OperatorSend` and `HandBack` move control between the operator and the agent. Operator turns are fenced in the model request and history is never rewritten.
- Feedback: `Stack.Feedback` records a signal per name, idempotently and owner-checked, appends a `feedback` audit record and a `FeedbackRecorded` event, and emits `gohan.feedback` with the labels `name` and `flow`.
- Blob provider id reuse: a blob uploads once per profile and later turns send the provider's id instead of the bytes. The ledger survives a resume on another store, an id from a different provider is never reused, and oversized input spills to the content store before it is persisted.
- The `adapter/postgres` module joins the workspace: the session log, runs, checkpoints, journal, audit, outputs, events, notes and redaction map ports on Postgres, with embedded migrations and an atomic journal seam that commits a tool write and its journal entry in one transaction.
- Scoped approvals: `ApproveScope(ttl)` resumes a suspended call with a granted scope, `ApprovalGrants(store)` binds the store, `stores.ResumeInput.ScopeTTL` carries the lifetime, and `Resume` writes the grant and its `granted_by_scope` audit record before the approved call executes. A grant is keyed on the verifying approving subject, never on the checkpoint's originator, its expiry derives from the approval instant rather than the recorded request expiry, and the bound store's TTL policy caps whatever the caller asked for (ADR-0162).
- Persisted compaction: a summary is appended with a deterministic publication identity (`stores.CompactionPublicationID`), the assembly collapses the covered history into one message, the same stage writes the `Compacted` audit record and the `Compacted` event, and every provider call reconciles a publication interrupted before its sinks landed — bound at each provider invocation, so a configured fallback or hedge path cannot bypass it. `WithCompactionFallback` and `WithCompactionGuard` are the build gates: a flow whose policy carries a compactor with no resolvable token count, no validating fallback or no guard is refused at `Build` by name and profile, and a blocked summary persists nothing, applies the injected fallback once and still refuses the provider call when the request stays over budget (ADR-0163).
- `task security:scan` runs `govulncheck` in every workspace module, taking the inventory from `go list -m` and failing closed on an empty inventory or a non-zero scan. The CI `security` job runs that task instead of a root-only scan, so every module of the workspace is scanned.

### Known limitations

- A native approval checkpoint written by a build before the checkpoint-envelope format change is refused with `ErrCheckpointIncompatible` rather than migrated; the tokens it carries are preserved, and the run must be re-driven from its persisted history.
- `Attach` still treats possession of a run identifier as sufficient to observe it: no ownership rule is specified for attach yet, so the repair records the boundary instead of silently introducing an access policy.

## [0.1.0] - 2026-10-05

### Added

- Attached and detached runs: a consumer attaches to a live run, catches up from the event log in order, and reattaches after a disconnect, while a detached run keeps going and coalesces its deltas in that log.
- Crash recovery: `Recover` reclaims a stale run and replays it from the last persisted turn — completed calls from the journal, reserved ones under their pinned key, never-started ones normally — resumes preempted runs before stale ones, and fails a run that cannot be re-run headlessly without breaking the session.
- `Inspect` answers a run's stored state and the input a suspended run waits for, from stores only and owner-checked, so any pod can serve it.
- Graceful shutdown and health: `Shutdown` refuses new runs, stops in-flight runs at persisted safe points, flushes pending writes and reports `ShutdownIncomplete` when the grace period ends with runs still in flight; `Ready` and `Health` report readiness during shutdown and under schema skew.
- A preempted run resumes through `Continue()` without approval, and a run stopped mid-call loses only its partial model call.
- Telemetry: a dependency-free port in the core with canonical `gohan.*` keys and emission from the governed call sites, a convention layer that renames keys per backend without a core change, TTFT/TPOT and loop-detection metrics with a label allowlist, and an `adapter/otel` module exporting the port over OpenTelemetry.
- Per-run logging carrying the canonical attributes, with message content, credentials and raw values excluded by construction at every level.
- Shared testkit: a scripted model, a cassette recorder and replayer with strict, by-turn and rerecord modes, fakes, fault injection, a goroutine-leak profile, and conformance suites for the model, runtime, chain and flow contracts.
- Host exec runner: typed argv, an explicit environment allowlist, a timeout that kills the whole process group, output capped per stream with a marker and the full content stored behind a retrievable reference.
- Notes: `notes_write` plus a context provider that reassembles saved notes into the session slot, so a note survives a run reset and a truncated history.
- An `examples` module of offline, key-free examples: a quickstart, an excursion with a visible permission decision, refunds redelivery, a durable workflow resumed from its journal, and a live denial that beats a later approval.
- Benchmarks for the tool chain, a raw call, the model chain and the prefix build, with a regression gate comparing a base and a head commit and caching its verdict by the commit pair.
- `task api:check` diffs each module's exported API against its last tag, and says so explicitly when a module has no tag instead of reporting a comparison it did not make.
- Core types and ports declared **v1-candidate** (M0.5): the port method sets, handle shapes (`Conversation`, `Flow[In, Out]`), sentinel/typed error set and the optional-interface growth pattern are fixed in shape; the root module is not tagged `v1.0.0` until M2's exit criteria pass. See `docs/design/api-review-m0-5.md`.
- M0.5 API review published after the three offline acceptance processes (`examples/kafka-refunds`, `examples/temporal-travel`, `examples/camunda-invoice`) passed against the memory stores (ADR-0083, ADR-0136). The `api/gohan.yaml` / `adapter/httpapi` half of the `api:check` gate is recorded as a gap and lands in M4.

### Changed

- The wall-clock budget is measured in elapsed monotonic time, so neither a store timestamp nor a system clock jump can move it.
- A repeated prefix build for the same request is allocation-free: the assembler memoises instead of allocating on every call.

[unreleased]: https://github.com/victorzhuk/gohan/compare/v0.4.10...HEAD
[0.4.10]: https://github.com/victorzhuk/gohan/compare/v0.4.9...v0.4.10
[0.4.9]: https://github.com/victorzhuk/gohan/compare/v0.4.8...v0.4.9
[0.4.8]: https://github.com/victorzhuk/gohan/compare/v0.4.7...v0.4.8
[0.4.7]: https://github.com/victorzhuk/gohan/compare/v0.4.6...v0.4.7
[0.4.6]: https://github.com/victorzhuk/gohan/compare/v0.4.5...v0.4.6
[0.4.5]: https://github.com/victorzhuk/gohan/compare/v0.4.4...v0.4.5
[0.4.4]: https://github.com/victorzhuk/gohan/compare/v0.4.3...v0.4.4
[0.4.3]: https://github.com/victorzhuk/gohan/compare/v0.4.2...v0.4.3
[0.4.2]: https://github.com/victorzhuk/gohan/compare/v0.4.1...v0.4.2
[0.4.1]: https://github.com/victorzhuk/gohan/compare/v0.4.0...v0.4.1
[0.4.0]: https://github.com/victorzhuk/gohan/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/victorzhuk/gohan/releases/tag/v0.3.0
[0.2.0]: https://github.com/victorzhuk/gohan/releases/tag/v0.2.0
[0.1.0]: https://github.com/victorzhuk/gohan/releases/tag/v0.1.0
