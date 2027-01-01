# Proposal

## Why

The `std/` policy, routing, hedging, retry, limits, context, cache, structured-output, recipe, flags, state, and YAML/flowdef packages contain 4 critical and 27 high/medium/low defects at baseline `4356bc5`. Most critically: `std/context/truncate.go` splits `ToolUse`/`ToolResult` pairs on `RoleUser` tool results; `std/cache/cache.go` fails on every tool-bearing request (`time.Duration` in `jsonv2.Marshal`) and hashes maps non-deterministically; `std/flow/defrun.go` crashes on every `listen` step and infinitely re-suspends nested/sequential `wait`/`listen` steps; and `std/assembly.go`'s package-global `prefixLast` memo breaks store/scope/version isolation and serves dropped/unkeyable requests as cache hits.

Findings owned here: `stdp5-1` through `stdp5-31` (see [review-2026-12-28-grill5-findings.md](../../../docs/design/review-2026-12-28-grill5-findings.md)).

## What Changes

- `std/context/`: keep `RoleUser` `ToolResult` messages attached to the preceding turn and match `ToolUse.ID`/`ToolResult.ID` sets in `Truncate`; ignore `CompactionOpaque`, use `>=` tie-break, and keep pair-complete `KeepRecent` in `Summarize`; preserve unmatched `ToolResult` blocks in `ClearToolResults`.
- `std/cache/` and `std/assembly.go`: fix `cache.Key` (`time.Duration` encoding, deterministic map order, strip `ExtraKey`, validate `Scope`); replace package-global `prefixLast` memo with per-instance store-consistent state carrying `PromptVersion`/`Profile.Version`/`operatorTurn` and skipping uncommitted/unkeyable entries; emit `Version` on `gohan.cache.hit`; add bounded capacity/eviction option to `cache.Store`.
- `std/flow/defrun.go`, `defcompile.go`, `std/flowdef/frontend.go`, `std/internal/yamlmini/`: handle non-approval `SuspendError` payloads in `defRuntime.Step`, persist satisfied suspension path map across nested/sequential `wait`/`listen`/approvals, match full `isControlError` in `StepTry`, deep-copy `cloneData` in `StepFork`, prefix child-flow `toolID`s, validate `switch.Classify` at compile time, fix `yamlmini` colon-in-list/zero-indent/CRLF parsing, and restrict `normalizeApproval` strictly to `Step.Call` on both JSON and YAML (with depth cap).
- `std/flow/{extract,judge,rag,fork,route,schema_check}.go` and `std/structured/`: validate JSON before populating `ToolUse.Args` on fallback repair and include `lastErr.Error()` in constrained repair; run `schemaCheck` in `Judge`/`Classify` and reject empty `labels`; fix `PartialView` (`closePartial`) string-literal braces and mid-string trimming; fix `Validate` nil pointers/float enums/`json:"-,omitempty"` and enforce JSON Schema bounds in `schema_check.go`; enforce strict schema in `Partial[Out]` and honor prior ceiling in `DecideTruncated`; route `flow.RAG` through stack governance + `PrincipalFrom` + copy `provided`; fix `fanWave` `MaxParallelChildren > 8` clamp, zero-cap deadlock, and `FailFast` check; clone and nil-check `flow.Route`.
- `std/route/`, `std/endpoint_pipeline.go`, `std/hedge/`, `std/limit/`, `std/retry/`, `std/flags/`, `std/state/`, and `std/{shield,journal,uncertainty,verify,explain_handler,presets,manifest,tool_filter}.go`:
  - Add `defer lease.Release()` in `endpoint_pipeline.go` and `fallback.go`.
  - Fix canonical `Journal -> Shield` completed `SideEffect` persistence on disconnect and preserve inner errors / `context.Cause` in `Shield`; include `stores.Reserved` in `UncertainKeys`; fail closed on `ByFingerprint` errors and scan all legacy candidates; fix `Verifier.Reconcile` audit-before-complete ordering, nil `Journal` guard, and `Verify -> Unknown`.
  - Fix `std/hedge` budget debit timing, clean primary preservation, secondary `ineligible` filter, HalfOpen primary selection, `gohan.hedge.fired`/`won` + `gohan.model.failover` metrics (using the label aligned in `reconcile-normative-contracts`), and `MaxExtra > 1` handling.
  - Guard `std/limit` bulkhead `release()` with `sync.Once` and pre-check `ctx.Err()` in `Acquire`; check `callCtx.Err()` unconditionally in `ToolLimits`.
  - Fix `std/retry` mid-backoff `ErrAdmissionDenied` masking, shift overflow, explicit zero backoff, and `retryAfterDelay` cap.
  - Fix `std/flags` multi-key stale short-circuit, `Watcher` waking on deny/expiry, mutex held across `Flags.Bool`, `WakeAt` drift, nil `Flags` panic, and zero `Freshness` on parse errors.
  - Fix `std/state/patch.go` RFC 6902 nested `null -> object` (`replace`) and `UseNumber()` exact 64-bit ints.
  - Fix `std/explain_handler.go` (405/500 problems, `Allow`, `HEAD`, nil stack, error redaction), `std/presets.go` (`WithTokenBoundary(false)`), `std/manifest.go` (duplicates/empties), and `std/tool_filter.go` (clone & deterministic error).

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. This change sets `skip_specs: true` because every item fixes a defect against already-normative contracts (`context`, `cache`, `languages`, `chains`, `structured-output`, `flags`, `flow`, `stores`).

## Impact

- Disjoint package ownership from `repair-std-security-and-governance` and `repair-std-telemetry-and-evals`; all three Wave 3 changes run in parallel.
- Coordinates `gohan.hedge.fired`/`won` metric label name with `reconcile-normative-contracts` (ADR-0252).
- Updates non-standard RFC 6902 oracle expectation in `std/state/patch_property_test.go:42-46`.
- No ADR required and no main capability spec edits.
