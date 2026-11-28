# Tasks

## 1. Contracts and decisions

- [x] 1.1 Apply the redaction delta. Replace the illustrative `KeySource` declaration with the qualified normative declaration in the redaction Contract. Preserve `redaction.failure-fails-closed`, origin ADR-0188, owner `core` and the detector-outage witness in `core/redaction_sinks_test.go`. Register only `redaction.tokens-use-tenant-key` with origin ADR-0220 and owner `std/redact`. Exercise the assembled redactor with two distinct tenant keys and the same session ID and input. Assert each output uses its own tenant's key.
- [x] 1.2 Record the decisions in ADR-0220. Regenerate docs/design/types.md with task spec:types.

## 2. Defaults record

- [x] 2.1 Correct the four mirrored-default comments in `core/build_options.go`.
- [x] 2.2 Inventory core default exceptions, typed defaults, composite literals, parity guards and prescribing spec references in `docs/design/architecture.md`.

## 3. Boundaries

- [ ] 3.1 Encode package-boundary import rules in `.golangci.yml`. Preserve the leaf rule and Redis lint invocation. Test an allowed and denied import for each rule, including a lookalike prefix.
- [x] 3.2 Move `KeySource` into `std/redact`. Extend `tools/apicheck -dump-ports` and `tools/gen_types_index.py` narrowly to check the qualified owner and full signature together. Update `tools/package_map.json` as needed. Test the exact owner and signature as a positive control. Test the same name in a wrong package and a wrong signature as separate negative controls. Keep `Block` and `Event` as vocabulary, outside port method sets.

## 4. Surface

- [x] 4.1 Preserve `model.key-validated-at-build`, origin R56 and owner `core` in `core/build_keys_test.go`. Exercise real `Build` with a registered adapter implementing `types.ProviderKeyValidator` and the credential source configured by `WithProviderKeys`. Test valid and invalid platform keys. The invalid key names its profile, refuses construction and makes no model call. Add a registered adapter without the validator as a control. Do not add a validator option or require validation from that adapter. Unexport the helper.
- [x] 4.2 Preserve `ClassifyProviderError` for its two-minor v0 deprecation period and retain adapter mapping tests, cache marks, egress counter, hedge sink tests and resume assertions. Remove only verified dead exports and record approved breaks.
- [x] 4.3 Apply the runtime delta. Preserve `DriveResume`'s signature and correct replay prose to say callers apply input before calling it. Coordinate the runtime prose handoff with packet 26.
- [x] 4.4 Preserve inherited `runtime.suspend-order`, `runtime.append-before-tool` and `runtime.done-after-finish` in `core/drive_lifecycle_test.go`. Retain their existing bindings, including other approved owners. Check suspension ordering, append ordering and finish before `Done`.

## 5. Closure

- [x] 5.1 Run the targeted lanes in the design and preserve the two named existing scenario witnesses.
- [x] 5.2 Enumerate wave-wide v0 additions, removals and signature changes, including graph constructors and untagged modules. Run `task api:check` separately.
  - Include the new `core/permission.ErrGrantRefused` and the same-signature redefinition of `std/permission.ErrGrantRefused` as the same sentinel. Record the identity change separately from signature changes.
- [ ] 5.3 Run required gates. Keep this row open until all pass.
  - `task lint` exits at root type-check: the ignored `scratchpad/oldredact.go` still refers to `types.KeySource`. The repository configuration guard refused the `.golangci.yml` rewrite, so the approved rules are not installed. The positive and lookalike controls passed with a separate config input.
  - `task spec` passed the types and provenance checks in the isolated checkout. The M4 gate covered 936 of 939 scenarios. The live Kafka, Temporal and Camunda load scenarios and their approved live bindings were absent.
  - `task test` stopped in the root leg in the isolated checkout. `std/evals` `TestBudget/concurrent_burst_admits_under_budget_and_drains_on_shutdown` observed 60 tokens of window spend instead of 90.
  - `task tools:test` passed (97 tests). `task api:check` passed in the isolated checkout without the stale ignored Go file.
