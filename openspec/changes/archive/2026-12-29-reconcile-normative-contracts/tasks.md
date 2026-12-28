# Tasks

## 1. Decision record and core-budget guard

- [x] 1.1 Write `docs/adr/0252-reconcile-normative-contracts.md` covering all contract reconciliations, exception promotions, `SignalEval` schema-version compatibility, hedge/deprecation label allow-list decisions, and the tightened `internal/` depguard boundary. Verify the file follows existing ADR numbering and formatting (`0251` -> `0252`).
- [x] 1.2 Tighten `.golangci.yml` so root `internal/` packages may import only `$gostd`, `github.com/victorzhuk/gohan/core/types`, and `github.com/victorzhuk/gohan/core/` (splitting any `std`/`testkit`-using helpers outside `core/`'s closure). Update `tools/lintbudget/` fixtures to prove `core -> internal -> std` and `core -> internal -> testkit` fail. Verify with `go run ./tools/lintbudget && golangci-lint run`.
- [x] 1.3 Document `permission.MinConfidence = 1` and the temporary deprecated `types.ClassifyProviderError` exception in `docs/design/architecture.md` §4.2a (citing ADR-0220). Confirm parity with `core/permission/gate.go:82-85` and `core/types/model_profile.go:141-184`.

## 2. Unfence frozen v1 ports and reconcile normative contracts

- [x] 2.1 Sync the 16 delta specs (`assembly`, `chains`, `context`, `flags`, `flow`, `identity`, `model`, `permission`, `release`, `runtime`, `stores`, `streams`, `subflows`, `suspension`, `telemetry`, `tools`) into `openspec/specs/*/spec.md`, splitting stale `// (illustrative)` markers out of normative port code blocks (`tools`, `runtime`, `flags`, `permission`, plus `languages` and `redaction`). Verify all 12 unfenced ports appear in `openspec/specs/*/spec.md` without `(illustrative)` in their block.
- [x] 2.2 Remove the 3 misplaced `v0.2.0` release/apicheck requirements and 6 ID-less scenarios from `openspec/specs/runtime/spec.md` (relocated and updated in `release/spec.md`), and stop before the shadow cancellation requirement. Convert the two ID-less stream scenarios to normative prose with references to `agui.message-id-stable`, `subflows.child-events` and `agui.subagent-events`. Verify zero `#### Scenario:` blocks lack `ID:` across all specs.
- [x] 2.3 Apply editorial, typo, and waiver alignment edits: `messages/spec.md:224,235` (`ClassContentPolicy`, 13 waived errors, prose-only shipped errors declared in normative Go blocks), `lifecycle/spec.md:42,47` (`ClassDeprecated`), `model/spec.md:285,1104` (`ClassDeprecated`, drop stale change prose), `release/spec.md:24,288` (fence `ShadowSuppressed`, drop stale delta prose), `runtime/spec.md:347` (drop stale change prose), `taint/spec.md:116` (drop dead `m1/design.md` link), `languages/spec.md:145` (`cel.dev/cel-go v0.33.2`), and `routing/spec.md:1` (title case).

## 3. Retire scenario exceptions

- [x] 3.1 Confirm the 6 `context.compaction-*` blocks, `runtime.no-goroutine-leak`, and `stores.run-for-session-expired` exist in their owning specs, rehome `smoke.send-through-each-constructor` as `streams.send-through-each-constructor` in both the registry and `core/lifecycle_admission_test.go`, and empty `openspec/scenario_exceptions.json` to `{}`. Verify with `python3 tools/spec_coverage.py --check-provenance --check-overview --overview docs/overview.md`.

## 4. Integration check

- [x] 4.1 Run `task spec:types` (after `repair-gates-and-tooling` lands `gen_types_index.py` fixes) and verify `docs/design/types.md` lists `Tool`, `Runtime`, `Stepper`, `Flags`, `GrantStore`, `Redactor`, `RedactionMaps`, `Detector`, `Lang`, `ExprLang`, `Program`, `DefinitionParser`, `RunSpendRecorder`, `SignalEval`, and `ExportRecord` with zero `drift`, zero `undefined`, and zero `duplicate`.
- [x] 4.2 Run `task lint`, `task spec`, and `openspec validate reconcile-normative-contracts --strict`; record exact exit statuses.

Apply the [shared acceptance checks](../IMPLEMENTATION_ORDER.md#grill-5-acceptance) before closing any task.
