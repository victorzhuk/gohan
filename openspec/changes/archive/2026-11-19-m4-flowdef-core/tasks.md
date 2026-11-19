# Tasks

Risk depth: existing-service-strict.

## 1. Contracts

- [x] 1.1 Sync the `languages` and `messages` deltas into the main specs and regenerate `docs/design/types.md`. The six asserted ids are already registered with `deferred_to: "M4"`; keep their `capability` and `origin` values. Both deltas sync together, because the catalog row the `messages` delta extends names the sentinel the `languages` delta declares.
  Acceptance: `openspec validate m4-flowdef-core --strict` and `task spec:types` pass; the regenerated index differs only by the sentinel.
- [x] 1.2 Freeze the definition model shapes: `Definition`, `Step`, the per-verb payload structs and the kind-to-payload correspondence; the `Compile` signature; the schema reference; and the sentinel. Review them against the frozen contract, the shipped registration surface (`WithNativeAgent`, `WithForeignAgent`, `FlowRequest.Name`) and the `languages` Contract.
  Acceptance: the shapes match `design.md`; `Lang`, `ExprLang`, `Program` and `DefinitionParser` keep the declarations the Contract carries, with no method added.

## 2. Behavior

- [x] 2.1 Implement `core/flowdef` and the `std/flowdef` front-end: the model, canonical JSON and YAML parsing through `std/internal/yamlmini`, and validation of every verb.
  Acceptance: `languages.unknown-call-rejected` passes for a `call` name that resolves to nothing; a rejected document names the line it failed on and drops no key.
- [x] 2.2 Implement Build admission for the call graph: name resolution against the shipped registry and `In`/`Out` schema compatibility between adjacent steps.
  Acceptance: `languages.unknown-call-rejected` names the step and the missing name; `languages.schema-mismatch-rejected` names both steps.
- [x] 2.3 Implement expression compilation and language admission.
  Acceptance: `languages.language-admission` passes with `ErrLangNotAdmitted` for an `ExprLang` whose declaration lacks `StepLimit`, and the script role is refused in v1.
- [x] 2.4 Implement the mandatory loop bound.
  Acceptance: `languages.unbounded-loop-rejected` rejects a `for` step without `max`; a `for` step with `max` compiles.
- [x] 2.5 Implement definition-step approval.
  Acceptance: `languages.approval-on-a-definition-step` asks regardless of the tool's `Effect`, and the `ApprovalRequest` names the definition and the step.
- [x] 2.6 Implement definition pinning: canonical-form hashing into the manifest, the version pinned per run, and `Explain` in canonical form.
  Acceptance: `engines.definition-pinned-across-deploy` passes; a deploy that replaces the definition leaves a pending run on the version it was pinned to.

## 3. Integration

- [x] 3.1 Run the six assigned scenarios, plus a concurrency check on parallel `Build` calls and a restart check that a pinned definition replays unchanged.
  Acceptance: `languages.unknown-call-rejected`, `languages.schema-mismatch-rejected`, `languages.language-admission`, `languages.unbounded-loop-rejected`, `languages.approval-on-a-definition-step` and `engines.definition-pinned-across-deploy` pass as exact-id subtests; the race detector is clean on the touched packages.
- [x] 3.2 Verify `task lint`, `task spec`, `task test` and `task api:check`, and add an `[Unreleased]` changelog entry.
  Acceptance: the four targets pass; the entry covers the definition model, the canonical front-end, compilation and Build admission.
  Status: `task spec:types` and `task spec:gate` pass (`registered=836 subtests=3315 covered=828 missing=8 missing_in_scope=0 unregistered=0 failed_legs=0`), `task test` passes across the workspace, `task api:check` reports the root module and `adapter/otel` compatible with their tags, and all four `task lint` steps report zero issues. The six exact-id subtests pass as named subtests, `go test -race` on the touched packages is clean, and the `[Unreleased]` entry covers the definition model, the canonical front-end, compilation and Build admission.
