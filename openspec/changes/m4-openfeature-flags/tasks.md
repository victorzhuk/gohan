Risk depth: existing-service-strict.

## 1. Contracts

- [ ] 1.1 Register the delta's scenario ids in `openspec/scenarios.json` as proposed with `origin: "m4-openfeature-flags"` and `deferred_to: "M4"`. Regenerate `docs/design/types.md`. Sync the flags delta. Verify `openspec validate m4-openfeature-flags --strict` and `task spec:types`.
  Acceptance: Both proposed scenarios are registered, the delta is synced, strict validation passes and the types index is current.
- [ ] 1.2 Freeze the adapter's mapping of the provider reason and the adapter's own evaluation clock to `types.Freshness`. Review the mapping against the frozen contract, the existing port and ADR-0078 and ADR-0079.
  Acceptance: The mapping distinguishes evaluated defaults from missing evaluations. No `core` or `std` changes or port method changes are required.

## 2. Behavior

- [ ] 2.1 Implement the OpenFeature bridge for all three flag types. Exercise provider evaluations and defaults with the SDK memory provider.
  Acceptance: `flags.openfeature-freshness` passes. A value equal to the caller's default is classified by the evaluation reason, not by value equality; `FromDefault` derives from the reason and `EvaluatedAt` is the adapter's stamp for a successful evaluation.
- [ ] 2.2 Preserve frozen snapshots and fail closed on unavailable live control state.
  Acceptance: `flags.openfeature-default-suspends` passes. An SDK fallback suspends the next effect, derives `FromDefault` from the reason and acquires a zero `EvaluatedAt` instead of a fabricated successful evaluation instant.

## 3. Integration

- [ ] 3.1 Run the assigned scenarios through the adapter and existing flag consumers. Check concurrent evaluations and outage recovery under the race detector.
  Acceptance: Both assigned scenarios pass. Frozen snapshots remain stable during an outage. Live control resumes only on fresh state or denies after the control wait. The race check passes.
- [ ] 3.2 Verify `task lint`, `task spec`, `task test` and `task api:check`. Add an `[Unreleased]` changelog entry.
  Acceptance: All four targets pass and the changelog describes the bridge and freshness behavior.
