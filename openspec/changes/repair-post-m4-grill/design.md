# Design

## Shape of the change

Twenty-one file-disjoint slices in three waves. Wave 1 is security, tenancy and the release gate; wave 2 is core correctness and std integrity; wave 3 is architecture conformance and governance. Each slice is one owner, one writable set, one verification command. Waves exist for dependency ordering, not for delivery scope.

No port is widened and no capability is added. `docs/design/compatibility.md` governs the frozen surfaces touched (`Stores`, `runtime.Runtime`); the repairs stay inside the optional-interface rule.

## Breaking list (v0)

Root is at `v0.3.0`; `task api:check` reports rather than fails. Everything below is listed in `CHANGELOG.md` under `*Breaking*` and must be the only breakages the check reports at wave close.

| Removed or changed | Replacement | Reason |
|---|---|---|
| `chains.Limits`, `chains.ToolLimits` | `std/limit.Limits`, `std/limit.ToolLimits` | Two exported policies drifted; the std pair is what presets emit. The core pair also races a captured closure variable and nil-panics without a ledger. |
| `anthropic.Config.APIKey` as the only credential | `Config.KeySource` (`types.ProviderKeySource`); `APIKey` seeds a static source, deprecated | The model spec mandates per-tenant key modes; a static key cannot express them. |
| `types.ClassifyProviderError` | per-adapter normalization | One provider's wire-code mapping reclassified another provider's errors. Deprecated, removed at v1. |
| Title prompt/recipe/profile in `core` | preset-supplied title seam; `std` owns the text and policy | Principle 9: every harness-authored string is an exported value outside the core budget. |
| `request_human` description strings in `core` | `std/flow` construction; reserved name, `HandoffError` and the terminal transition stay core | Core budget §4.2a. |

`stores.Checkpoint.SchemaVersion` stays. Attempting removal exposed a load-bearing consumer: `PlanResume` refuses a newer-schema checkpoint from the domain value, and the envelope version never reaches that path. Removing the field would change an exported signature and ripple into the postgres, MCP and eino adapters with no functional gain, so the change takes its recorded fallback: the field becomes the single declared exception to "domain types carry no schema metadata", equality normalises it, and ADR-0206 states the exception in the spec.

## Decisions

1. **Tenancy stamping is fail-closed, not fail-open.** `NewRuns` defaults its run-info source to `types.RunInfoFrom` and `Build` passes it explicitly, mirroring `SessionLog.principal`, which errors when it cannot resolve a principal. A store that cannot name a tenant must not write `""`, because the `(tenant, operation_id)` uniqueness index turns `""` into a cross-tenant namespace.

2. **Approval needs a decided input, and the enum keeps `Approve` at zero.** Reordering `ApprovalVerdict` would shift persisted integers. Instead every consumption site requires `resumeDecided(in)`, and the enum documents the hazard. The v1 option — a pointer verdict or an explicit `Undecided` zero — is recorded here and not implemented.

3. **Panic containment lives in the scheduler, not in the chain.** `governedToolExec` recovers per chain step; an empty chain or direct `runtime.Schedule` bypassed it. The worker and the sequential path recover, so the guarantee holds for every composition.

4. **A failed execution never journals success.** `Journal.Complete` runs only after a successful call. An errored side-effect call stays `Reserved`, which is the state `Verify` reconciles; writing the zero `ToolResult` turned a timed-out side effect into a durable "succeeded, empty".

5. **The shield stays scoped to `SideEffect`.** Foreign cancellation settles committed `SideEffect` calls; an interrupted `Idempotent` call reconciles through the uncertainty path, which is safe by the effect taxonomy. ADR-0206 records the runtime sentence.

6. **One private-range matcher.** `core/types` owns the address test used by `std/egress` and `adapter/docker`; the sandbox spec's "same private-range rules" becomes true by construction rather than by two similar functions.

7. **Cache entries are written when the run settles clean.** The store has no delete, so a poisoned entry is permanent. Pending keys are recorded during lookup misses and purged on `Uncertain`, guard-block, refusal and `max_tokens` transitions.

8. **Core-budget moves keep behavior identical.** Each moved default is threaded through the existing construction seam (`Preset.Options()`, `std.Defaults()`, `Build`); no resolved value changes. A moved surface that would change a handle or port shape becomes its own change.

9. **A gate and a client read the same policy differently, on purpose.** `egress.CheckURL` carries no allow list when its policy has none: a delivery boundary denies by resolved address. The HTTP client keeps default-deny for an empty list. The distinction is one private flag, documented on both sides.

## Risks and mitigations

- Deleting `chains.Limits` breaks any embedder that wired it. The `*Breaking*` entry names the replacement; the std steps take the same `runtime.Step` shape.
- `StorageOpt` support varies by Docker storage driver. A daemon that rejects it fails the sandbox open with the daemon error rather than silently running unbounded.
- The notice-lane policy binding could conflict with the generated ogen surface. Fallback: ship the hardened resolve-and-check gate alone and file the client wiring with the exact blocker.
- `apicheck` comparing completed method sets can surface unrelated widening at first run. Only embed-caused widening is fixed here; other findings are reported.

## Rejected on verification

Two review findings do not survive contact with the code and are recorded here rather than fixed.

1. `MemoryEventLog.compactionPubs` growth is not a leak: the field is documented as retained outside the ring on purpose, because ring overwrite and `Expire` must not lift a publication, and two scenarios pin that idempotency contract. Deleting entries with the ring would invert a deliberate guarantee, so retention stays and the bound is the number of accepted compaction publications.
2. Checkpoint tokens are not deleted on consume. `PendingInput` after consumption and `ResumeReady` listing a consumed checkpoint are both pinned behaviours a crashed resume depends on, so the token map is bounded by a TTL sweep at insertion instead of deletion at consumption.

A third finding — a construction-time panic in the skills source — was rejected before implementation: the code path does not exist.

## Verification

Per slice: `task lint` and the touched module's short tests. Per wave: `task spec`, `task api:check`. Final: `task spec`, `task test`, `task api:check`, `task examples:test`.

Wave 1 evidence: tenant roundtrip under `Build`-wired stores and cross-tenant isolation; empty `Continue()` on an approval checkpoint does not release the call; `ErrNoProviderKey` reaches the platform key while other errors propagate; a redirect carries no `x-api-key`; the gate refuses CGNAT and metadata addresses and accepts public ones; `adapterverify` lists all 17 modules with status and exits zero.

Wave 2 evidence: a cache-hit prefix charges at the cached rate; an errored side-effect call replays through `Verify`; settled asks do not inflate the admitted total; a mid-batch error leaves no dangling `tool_use`; a panic in a parallel batch returns `Failed` under `-race`; a duplicate run id is refused; a shadow `Continue` holds no primary lease; N consume cycles leave constant live entries; a failed spool roll reopens; a notice with an outsized `Retry-After` dead-letters at its deadline; a symlinked `SKILL.md` is refused; an embedded secret taints; overlapping redaction spans are fully covered; a principal-less cache key errors.