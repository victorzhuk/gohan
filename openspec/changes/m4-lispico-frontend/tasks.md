Risk depth: existing-service-strict.

## 1. Contracts

- [ ] 1.1 Register no new id: the delta carries the existing row `languages.same-definition-two-front-ends`, whose registry entry already exists with `capability: "languages"` and `deferred_to: "M4"`. Confirm that row, regenerate `docs/design/types.md`, and sync the `languages` delta. Verify `openspec validate m4-lispico-frontend --strict` and `task spec:types`.
  Acceptance: the existing row is unchanged and present; the delta carries exactly one added requirement and no other id; strict validation and the types check pass.
- [ ] 1.2 Freeze the front-end surface (`DefinitionParser` name and capabilities, the s-expression mapping of the ten step verbs), the canonical-equivalence assertion and the restricted evaluation mapping (empty base, `ExprBudget` to evaluation resource limits, `Cost()`). Review them against `core/flowdef` and the languages Contract, and re-verify the pin `github.com/victorzhuk/go-lispico v0.18.0` against the module proxy, recording the actual version.
  Acceptance: shapes match the design; no shipped signature or required port method changes; the recorded pin matches the design or the design is amended with the observed version.

## 2. Behavior

- [ ] 2.1 Implement the Lisp definition front-end and the canonical-equivalence assertion: one flow written as YAML and as Lisp parses to identical canonical bytes and the same manifest hash.
  Acceptance: `languages.same-definition-two-front-ends` passes as an exact-id public acceptance subtest asserting `bytes.Equal` over the canonical encoding and equality of the manifest hash from `Build`; a malformed form fails the parse with a named position.
- [ ] 2.2 Implement the restricted `ExprLang`: `Compile` over an empty-base dialect, `Eval` under the mapped resource limits and the context deadline, `Cost()` from the parsed form, and refusal of a non-empty `ExprEnv.Funcs`.
  Acceptance: the adapter declares exactly `Deterministic|StepLimit`; an unknown or host name fails closed; an over-budget evaluation fails `Permanent`; a definition carrying `approval: required` still asks through the step gate.
- [ ] 2.3 Admit the adapter at `Build` and confirm the tier boundary: `Build` parses a Lisp definition through the declared front-end, and the scripts tier stays unadmitted.
  Acceptance: a Lisp definition builds and hashes, `adapter/cel` remains the default `ExprLang`, no `ScriptLang` is declared, and the shared expression scenarios owned by `m4-cel-expressions` are unchanged.

## 3. Integration

- [ ] 3.1 Run the assigned scenario with crash and concurrency checks where they apply: canonical hashing is stable across runs and processes, and the evaluator holds its limits under concurrent evaluation.
  Acceptance: `languages.same-definition-two-front-ends` passes; the manifest hash is equal across repeated builds and across processes; `go test -race` is green on the adapter package with bounded workers.
- [ ] 3.2 Verify `task lint`, `task spec`, `task test` and `task api:check`. Add an `[Unreleased]` changelog entry.
  Acceptance: all four targets pass; the changelog names the Lisp front-end, the restricted expression mode and the module pin.
