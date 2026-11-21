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

7. **Cache entries are written when the run settles clean.** The store has no delete, so a poisoned entry is permanent. Pending keys are recorded during lookup misses and published only through `CommitPrefixCache`; `DropPrefixCache` discards them on `Uncertain`, guard-block, refusal and `max_tokens` finishes. No in-repo composition wires `WithCacheStore` today, so the settlement calls are the host's contract on an exported API: a host that wires the store must commit on a clean settle and drop otherwise, and the pending registry caps at 256 runs so an unwired host degrades to misses rather than growth.

8. **Core-budget moves keep behavior identical.** Each moved default is threaded through the existing construction seam (`Preset.Options()`, `std.Defaults()`, `Build`); no resolved value changes. A moved surface that would change a handle or port shape becomes its own change.

9. **A gate and a client read the same policy differently, on purpose.** `egress.CheckURL` carries no allow list when its policy has none: a delivery boundary denies by resolved address. The HTTP client keeps default-deny for an empty list. The distinction is one private flag, documented on both sides.

10. **Titling becomes a stack seam.** Core keeps the child lifecycle, gating, dedupe and persistence; `std` owns the instruction, the recipe and the cheapest-profile rule, bound once per stack through `WithTitleHook`. A bare `Build(WithModels(...))` therefore stops installing automatic titling — a recorded `*Breaking*` change with the migration named (compose `std.Defaults()`, a preset, or the hook). The automatic path keeps its text-only request shape; the public `Title` recipe keeps its constrained-schema shape, so one implementation serves two request modes rather than two generators.

11. **The handoff tool gains a std constructor and keeps its core one.** `std/flow.NewRequestHumanTool` becomes canonical; `core.NewRequestHumanTool` stays for two v0 minors as a frozen legacy implementation with its literals in an internal compatibility leaf. Core keeps the reserved name, `HandoffError` and the terminal transition. No break today.

12. **Provider classification moves into each adapter.** `types.ClassifyProviderError` is deprecated and no longer called by shipped adapters; each adapter owns an unexported classifier over the same `types.ErrorClass` outcome contract. A previously recognized response must not change class as a side effect.

13. **The tool default table is one immutable baseline in `internal/tooldefaults`.** A Build-only seam cannot preserve the pinned standalone contract (`NewTool` reports and enforces its defaults before any stack exists), and moving the table into `std` would force either a behaviour change or a generated compatibility copy. The narrow exception: one immutable table plus one output-cap literal in a neutral internal leaf, `std.DefaultToolDefaults` as the public policy and preset wiring, no global registration, no port change. Recorded as an approved exception to the core-budget rule, not a new convention.

14. **The examples depguard rule is recorded, not landed.** The host config guard cannot verify a `golangci-lint` config edit in the tool process, so `examples/.golangci.yml` stays unchanged and the boundary is convention. The settled deny-only rule, to be landed from a host shell:

    ```yaml
    depguard:
      rules:
        # desc: an example is a consumer; test helpers are shared only through examples/testinfra.
        examples-no-internal-or-cross-example:
          files:
            - "$all"
          deny:
            - pkg: "github.com/victorzhuk/gohan/internal"
              desc: an example never imports an internal package
            - pkg: "github.com/victorzhuk/gohan/examples/camunda-invoice"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/catalog-enrichment"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/data-analyst"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/excursions"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/invoice-extraction"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/kafka-refunds"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/ops-agent"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/pr-review"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/quickstart"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/research-report"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/support-triage"
              desc: examples never import another example
            - pkg: "github.com/victorzhuk/gohan/examples/temporal-travel"
              desc: examples never import another example
    ```

    Landing step: place the rule under `linters.settings` beside `forbidigo`, enable `depguard` in `linters.enable`, then run `bin/golangci-lint run -c examples/.golangci.yml ./examples/...`. `examples/testinfra` stays allowed because `quickstart` and `excursions` import it for shared test helpers.

15. **Redaction leaves identifiers intact.** A content-addressed ref is a hex digest, and a digit run inside it is not a phone. The detector skips a candidate only when it sits in a maximal hexadecimal run of at least 24 characters — a `<gohan:kind:hex>` body or the shortest digest identity — so `ref4155552671` is still redacted as a phone while a 64-hex ref survives byte-identical. Two regressions pin both edges. Adjacency to a single hex byte was the first shape and is rejected: one content-controlled prefix byte would hide a number.

16. **A scripted fixture answers the detached title run.** The title child run is detached by contract and lands after the first `Done`, so a fixture that shares one strictly ordered model tape can have a turn stolen mid-send. Each example's scripted model returns a fixed title for a `title`-tagged request without touching the primary cursor; the title contract, the shipped demo behaviour and the expected costs stay unchanged.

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