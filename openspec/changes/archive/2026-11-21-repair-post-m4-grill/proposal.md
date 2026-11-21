# Proposal

## Why

M4 closed with the scenario gate, lint, the short suite and the API check green. Those gates cannot see a class of defects that live outside their assertions: a fail-open tenancy stamp in the Postgres wiring, approval and guard zero values that authorize by omission, budget accounting that drifts across resumes, durable-write errors discarded at terminal transitions, memory that only grows in long-lived stores, test skips that mask the regression under test, a release gate that ignores half the adapters, and three private-range decisions that disagree.

Eight bounded reviews produced the findings; every load-bearing claim was re-verified against the tree before this change. Nothing here adds capability. Each item is a defect repair on shipped code.

## What Changes

- Postgres `Build` wires run info into `Runs` and `Checkpoints` so a tenant is never stamped `""`; the stale `Stale` state literals become parameters.
- Approval verdicts require a decided resume input at every consumption site; a standing grant stops widening decider deny-class verdicts; a zero-value decision asks.
- Provider adapters: the OpenAI platform-key fallback triggers only on `ErrNoProviderKey`; Anthropic gains a `ProviderKeySource` and a redirect-refusing client with a timeout.
- Docker sandbox: the private-range matcher (including the carrier-grade NAT block) is shared with `std/egress`; `SandboxPolicy.Disk` maps to `StorageOpt`, and a PID limit is set.
- The HTTP notice lane resolves hostnames and checks every address, and constructs its notifier through a bound egress policy.
- The adapter release gate enumerates `go.work` modules, with explicit `pending`/`blocked` statuses where a module cannot pass yet.
- Core runtime: the journal never records a fake success for an errored call; panics in parallel and sequential tool batches become `Failed` results; settled results render before a batch error returns.
- The native approved-ask path runs under `ReplayReservation`, mirroring the foreign path.
- Store integrity: `checkpointEqual` compares values, not representation; `MemoryRuns.Start` refuses duplicate run ids; long-lived memory maps evict; schema upcasting reports only successes.
- Conversation surface: nil-stack guards, shadow-mode `Continue`, principal checks on `ActiveRun`, a lease-wait helper that honours the request context, a terminal close that never dangles, and egress redirect hardening.
- Limits: one canonical policy in `std/limit`; `chains.Limits` and `chains.ToolLimits` are deleted. The model step folds cache usage before charging, charges accumulated usage on every exit path, records cost, and checks tree cost before a tool call.
- Std infrastructure: spool rollback and recovery are repaired, notice deadlines and retry clamping land, retry yields after the first chunk, skills reads are contained, env-key mapping is injective, webhook endpoints are validated.
- Std policy: taint matches embedded secrets, redaction merges overlapping spans, the assembly cache never stores a failed run, cache keys require identity, and permission quorums are locked.
- Architecture conformance: spec sync for `Journal.Reserve`, the shield scope and `BlockBase.Seq`; `apicheck` compares completed method sets; the title generator, `request_human`, provider classification and `NewTool` defaults move to their budget-correct packages.
- Test honesty: three skip sites become failures; two research-report scenarios are registered as deferred with the reason recorded.
- Docs and lint drift: adapter statuses, release version, capability counts and the examples depguard rule.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None as a delta. Four spec-text corrections ride this change: the `stores` `Journal.Reserve` block matches the shipped signature, `stores` records `Checkpoint.SchemaVersion` as its single declared schema-metadata exception, the `runtime` foreign-cancellation sentence is clarified for interrupted idempotent calls, and `messages` declares `BlockBase.Seq` ownership. Each is a stale-text correction recorded in ADR-0206 and applied to the spec directly under the repository spec-edit workflow, so the package declares `skip_specs: true`: it introduces no new requirement, and a MODIFIED block would restate whole requirements and could drop scenarios.

## Impact

Root module (`core`, `std`) and the `adapter/{postgres,openai,anthropic,docker,httpapi,agui,e2b,mcp,adkgo,eino}` modules, `tools/{adapterverify,apicheck,gen_types_index.py}`, `openspec/scenarios.json`, the `stores`/`messages`/`runtime` specs, `docs/design/types.md`, `docs/overview.md`, `docs/design/architecture.md`, `examples/.golangci.yml`.

Breaking in v0, recorded in `CHANGELOG.md` and `design.md`: `chains.Limits`/`chains.ToolLimits` deleted, the Anthropic config shape, and the deprecated provider-error classifier and title/`request_human` shims.