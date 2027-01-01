# Tasks

## 1. Decision record

- [ ] 1.1 Write `docs/adr/0258-runtime-audit-export-and-expr-budgets.md` defining audited graph export (`FromWorkflow`/`FromRunnable`) and introspection-unavailable refusal, ADK checkpoint compatibility, and `ExprLang` conversion/materialization budget scope. Verify numbering follows `0257`.

## 2. Eino and ADK-Go adapters

- [ ] 2.1 Update `adapter/eino/einoflow/graph.go`, `adapter/adkgo/adkflow/graph.go`, and the Eino runtime tool bridge (`adapter/eino/runtime.go:479-494,512-524`) to bind full `ToolUse` call identity, validate target tool name, stamp result ID, and enforce builder-owned component audit on `FromWorkflow`/`FromRunnable` (`runtime.graph-export-audited`).
- [ ] 2.2 Update `adapter/adkgo/{runtime,tool_bridge,bridge}.go` to stop duplicating the pending assistant turn in checkpoints, clear `suspendPayload` with `suspendErr`, propagate marshal errors, reject empty required backend checkpoint bytes (`runtime.go:164-166,180-182`) while preserving valid backend-less start state, and preserve exact numeric lexemes with `UseNumber()`. Preserve the live `agent.Context` on both resume paths: `replayCall` (`runtime.go:570`) wraps with plain `types.WithToolUse` and hides `agent.Context`, so imported tools refuse with `ErrAdkContextRequired`; route replay through `withToolUse`/`governedCtx` like fresh dispatch. Verify with `timeout 2m go -C adapter/adkgo test -timeout 2m -race -p 2 ./...`.
- [ ] 2.3 Update `adapter/eino/{runtime,foreign_model}.go` to propagate checkpoint marshal errors, reject empty required backend checkpoint bytes (`runtime.go:108-110,124-126`), map multimodal blocks and unify live vs replay tool result shape, gate `NewForeignModel` call emission on permitted terminal reasons, emit identity-only previews, and cancel a child context on consumer early exit. Reject negative completion/cached token counts before emitting measured usage (`foreign_model.go:427-428,540-547`), and bound streamed-text retention plus aggregate tool staging across calls (`foreign_model.go:410,437-491,558-564`). Verify with `timeout 2m go -C adapter/eino test -timeout 2m -race -p 2 ./...`.

## 3. Language, decider, flags, OTel, and Langfuse adapters

- [ ] 3.1 Update `adapter/lispico/expression.go:161` and `adapter/cel/cel.go:175,240` to bound input/output conversion work and check `ctx.Done()` during container materialization (`languages.adapter-conversion-bounded`). Verify with `timeout 2m go -C adapter/cel test -timeout 2m -race -p 2 ./...` and `timeout 2m go -C adapter/lispico test -timeout 2m -race -p 2 ./...`.
- [ ] 3.2 Update `adapter/jev/{jev,schema}.go` to enforce the emitted JSON Schema keywords (`minimum`/`maximum`/`minLength`/`maxLength`/`pattern`, plus `minItems`/`maxItems`/`minProperties`/`maxProperties` or construction-time refusal of unsupported keywords), match numeric enums against `json.Number` answer values (`jev.go:110-111` decodes `float64`, `schema.go:142-148`), and require one bounded JSON doc in `decodeAnswer`. Verify with `timeout 2m go -C adapter/jev test -timeout 2m -race -p 2 ./...`.
- [ ] 3.3 Update `adapter/openfeature/flags.go:80,99` (return default + zero `EvaluatedAt` on `ERROR`/empty reason) and `adapter/otel/{export,otel}.go` (atomic `MaxInstruments` reservation + release on failure). Verify with `timeout 2m go -C adapter/openfeature test -timeout 2m -race -p 2 ./...` and `timeout 2m go -C adapter/otel test -timeout 2m -race -p 2 ./...`.
- [ ] 3.4 Update `adapter/langfuse/{export,skills,client}.go` to track all expected event IDs per record on HTTP `207`, hash/verify skill content digests with one version policy across `List`/`Load`, refuse redirects by default, and redact server-controlled ingestion error bodies before they reach delivery diagnostics (`export.go:159-172` forwards raw messages that can echo credentials or eval content). Verify with `timeout 2m go -C adapter/langfuse test -timeout 2m -race -p 2 ./...`.

## 4. Integration check

- [ ] 4.1 Register new scenario IDs in `openspec/scenarios.json`, remove the 5 consumed rows from `docs/backlog.md` upon archive, and run `just lint`, `just spec`, and `just test` (`-short`) across the workspace. Run bounded `-race` suites in all eight affected adapters. Prove both graph adapters reject unverifiable nodes and accept a fully governed graph.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
