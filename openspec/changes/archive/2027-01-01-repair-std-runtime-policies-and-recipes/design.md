# Design

## Context

The 31 defects in `std/` runtime policies and recipes stem from edge-case violations of existing contracts: message pairing assumptions in `Truncate`/`Summarize`, Go 1.27 `jsonv2.Marshal` defaults in `cache.Key`, shared package-level memo state in `assembly.go`, single-path replay state in `defRuntime`, missing `defer` cleanup in half-open circuit probes, canonical `Journal -> Shield` cancellation interaction, and string/number handling in `partial.go`, `yamlmini`, and `state/patch.go`.

`.openspec.yaml` sets `skip_specs: true` because no normative contract changes (metric label alignment is owned by `reconcile-normative-contracts`).

## Decisions

- **`Truncate` & `Summarize`:** Never open a new turn on a `RoleUser` message carrying `ToolResult` blocks; check `droppable` by matching `ToolUse.ID` and `ToolResult.ID` sets exactly. In `Summarize`, ignore `CompactionOpaque` when computing `covered`, break ties with `>=`, and align `KeepRecent` cuts to pair-complete boundaries. In `ClearToolResults`, skip results without a matching `ToolUse` or belonging to excluded tools.
- **`cache.Key` & `StablePrefix`:** Marshal requests with deterministic key order and `FormatDurationAsNano(true)` (or `encoding/json.Marshal`), strip `chains.ExtraKey`, and reject scopes other than `ScopeShared`/`ScopeUser`. Move `prefixLast` memoization onto the `StablePrefix` instance, key by store/scope/`PromptVersion`/`Profile.Version`/`operatorTurn`, return unmarked requests when `!ok` from `cacheKey`, and never cache uncommitted misses. Bound `cache.Store` with an explicit LRU/capacity ceiling.
- **`defRuntime` & `yamlmini`:** Only assert `[]types.ToolUse` when `se.Reason == types.HumanApproval` (or `spath == ""`). Persist a path-keyed map of satisfied `wait`/`listen` payloads in `st.Backend` and thread it through `do`, `for`, `switch`, `try`, `fork`, and child `CallFlow` calls. Align `defrun.isControl` with `std/journal.go:isControlError`. Deep-copy `flowdef.Data` in `cloneData` and prefix child `toolID`s with the caller path. In `yamlmini`, require whitespace/EOL after mapping `:`, support zero-indent block sequences under empty mapping keys, and strip `\r`. Scope `normalizeApproval` strictly to `Step.Call` nodes and run it (with depth limit) on both JSON and YAML.
- **Breaker, journal, shield, verify:** Add `defer lease.Release()` right after `b.Admit()` in both `endpoint_pipeline.go` and `fallback.go`. On disconnect under `Journal -> Shield`, persist `j.Complete(context.WithoutCancel(ctx), key, res)` when the shielded tool returned a completed `res`, and preserve non-nil inner errors and `context.Cause(ctx)` in `Shield`. Include `stores.Reserved` in `UncertainKeys`, fail closed on `ByFingerprint` errors, and scan all legacy candidates. In `Verifier.Reconcile`, guard nil `Journal`, treat `Verify -> Unknown` as unsettled, and append audit before completing the original entry.
- **Hedge, retry, limit, flags:** Refill hedge budget per base call on entry, debit only when `<-timerC` fires, never overwrite a clean primary completion with a secondary error, filter `ineligible` on secondary targets, identify the primary from `Candidates()`, emit `gohan.hedge.fired`/`won` and `gohan.model.failover` using ADR-0252's aligned labels, and handle or clamp `MaxExtra`. Wrap bulkhead `release()` in `sync.Once` and pre-check `ctx.Err()` in `Acquire`. Preserve prior `ClassTransient` errors in `retry` when a subsequent attempt hits admission refusal. Evaluate all keys before returning `TaintAsk` in `std/flags`, wake `Watcher` on any non-waiting verdict, drop `c.mu` around `Flags.Bool`, and anchor `WakeAt` to `firstStale`.
- **Extraction, structured, RAG, fork, state:** Validate JSON before putting repair bytes into `ToolUse.Args`, always include `lastErr.Error()` in repair messages, run `schemaCheck` in `Judge` and `Classify`, reject empty `labels`, guard `closePartial` brace parsing with `!inString`, fix `Validate` nil pointers/float enums, emit RFC 6902 `replace` on nested `null -> object`, and decode `state/patch.go` with `UseNumber()`. Route `flow.RAG` through stack governance.

### Cache settlement and memo lifetime

Publish pending prefixes only on successful settlement. Partition pending writes by tenant and run ID. Without a run ID, read published entries but do not queue writes. Warm the assembler's instance memo from published entries, and recheck the store on every memo hit. Restore the reader's cost tags on a hit. A zero-value assembler still builds requests but owns no memo. The allocation witness measures a reused `NewStablePrefix` instance. The two cache scenarios publish before asserting a hit; uncommitted and dropped entries still miss.

### RAG policy binding

Keep the `RAG` signature. Resolve the retriever through `Stack.RecipeToolCall` using the active native flow or the unique registered binding. Reject ambiguous, changed, and non-`ReadOnly` bindings before execution. Use the selected flow's native gate and tool chain, and apply the stricter configured or inherited tool-call limit. Standalone retrieval with no binding retains the default permission gate. Keep the tool-result injection guard before answer assembly.

## Verification

Run `timeout 4m go test -timeout 4m -race -p 2 -parallel 2 ./std ./std/context/... ./std/cache/... ./std/flow/... ./std/flowdef/... ./std/internal/... ./std/structured/... ./std/route/... ./std/hedge/... ./std/limit/... ./std/retry/... ./std/flags/... ./std/state/...` plus `just lint`.
