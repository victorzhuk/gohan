# Design

## Context

`docs/design/types.md` is generated from `openspec/specs/*/spec.md` and feeds `task spec:types`. At `4356bc5`, `tools/gen_types_index.py:67` skips an entire fenced Go block whenever `(illustrative)` appears anywhere in it, leaving 12 frozen v1 ports unchecked. In addition, several Grill 4 additions (`RunSpendRecorder`, `SignalEval`, `MaxTotalTokens`, HTTP 429 retry, `EmbedFunc`/`TranscribeFunc`) landed partially in code or one spec without updating the owning normative Contract block. Separately, `.golangci.yml:11-20,54-69` allows `core/` to import `internal/`, and `internal/` to import `std/` and `testkit/`.

**ADR reservation:** `ADR-0252` covers all specification reconciliations, exception promotions, editorial corrections, and the tightened `internal/` dependency rule.

## Decisions

- Keep the shipped Go API stable wherever code already represents the intended design (`Assembler` as function type, `FlowFunc` with `...FlowOption`, `Approval` without `Verdict`, `ResumeInput` carrying `Verdict` and `ScopeTTL`, `FlagSnapshot` as `map[string]any`, `*types.HandoffError` for tool-raised handoff). Move `EmbedFunc`, `EmbedMiddleware`, `TranscribeFunc`, and `TranscribeMiddleware` into `core/chains/media_chain.go` with compatibility aliases in `std/embed.go` and `std/transcribe.go` so `core/chains` owns all chain function types before v1. Do not add speculative wrapper interfaces.
- Split `// (illustrative)` helper snippets into separate fenced blocks so every frozen v1 port (`Tool`, `Runtime`, `Stepper`, `Flags`, `GrantStore`, `Redactor`, `RedactionMaps`, `Detector`, `Lang`, `ExprLang`, `Program`, `DefinitionParser`) stands in a normative Go block and is verified by `task spec:types`.
- Keep `ExportRecord` at schema version `1` with `SignalEval` and `ExportRecord.Eval` treated as an additive signal extension: older readers MUST ignore or permanently reject unknown signal kinds explicitly rather than crashing or silently dropping records; payload exclusivity applies (`Span`, `Metric`, or `Eval` matches `Signal`).
- Reconcile hedge and deprecation metrics: `telemetry` adds `successor` and standardizes hedge and failover endpoint attribution on the existing bounded `target` key (a low-cardinality profile or endpoint key, never a raw URL or identity label), recorded in `ADR-0252` and aligned across `chains/spec.md` and `std/telemetry/metrics.go` (`repair-std-runtime-policies-and-recipes` emits the hedge/failover counters).
- Relocate the 3 `v0.2.0` release/API-check requirements out of `runtime/spec.md` into `release/spec.md`, updated to reflect current per-adapter pin policy (`tools/adapterverify/main.go`). Keep the two stream requirements and their assertions as prose with links to the existing AG-UI and subflow scenarios.
- Promote all 9 `openspec/scenario_exceptions.json` entries into their owning specs so the file becomes `{}` (coordinate with `repair-gates-and-tooling` when enabling the ID-less scenario failure in `tools/spec_coverage.py`).
- Tighten `.golangci.yml` so root `internal/` packages reachable from `core/` may import only `$gostd`, `core/types`, and `core/` (keep any `std`/`testkit`-dependent support packages outside `core/`'s import closure, verified by `tools/lintbudget`).
- Pure editorial/typo/block-split updates recorded here without separate delta spec files:
  - `openspec/specs/messages/spec.md:224,235`: fix `ClassContentPolicy` spelling, align error-catalog waiver count (13 vs 3) with `tools/gen_types_index.py:322-326`, and ensure prose-only shipped errors (`HandoffError`, `ErrBatchOverrun`, `OperationExistsError`, `ErrJournalFingerprintMismatch`, `ErrRunNotFound`, `ErrCompactionPayload`, `ErrShadowConfig`, `CaseLineError`) are declared in normative Go blocks.
  - `openspec/specs/lifecycle/spec.md:42,47`: fix `ClassDeprecated` spelling.
  - `openspec/specs/taint/spec.md:116`: remove dead reference to `openspec/changes/m1/design.md:239`.
  - `openspec/specs/languages/spec.md:22-79,145`: fix `cel.dev/cel-go v0.33.2` and split `// (illustrative) the flowdef data model` out of the `Lang`/`ExprLang`/`Program`/`DefinitionParser` block.
  - `openspec/specs/redaction/spec.md:16-60`: split `// (illustrative)` helpers out of the `Redactor`/`RedactionMaps`/`Detector` block.
  - `openspec/specs/routing/spec.md:1`: title-case `# Routing Specification`.
- Update `docs/design/architecture.md` §4.2a to list `permission.MinConfidence = 1` and the temporary deprecated `types.ClassifyProviderError` exception (referencing ADR-0220).

## Verification

After applying ADR-0252 and syncing all deltas (plus the 6 editorial edits):
1. Run `python3 tools/gen_types_index.py` (with `task spec:types` once `repair-gates-and-tooling` lands) and confirm zero `drift`, zero `undefined`, zero `duplicate`, and all 12 unfenced ports reported as `match`.
2. Run `python3 tools/spec_coverage.py --check-provenance --check-overview --overview docs/overview.md` and confirm `openspec/scenario_exceptions.json` is empty (`{}`).
3. Run `go run ./tools/lintbudget && golangci-lint run` and verify a synthetic `core -> internal -> std` fixture is rejected.
4. Confirm `openspec validate reconcile-normative-contracts --strict` passes before implementation and archive.
