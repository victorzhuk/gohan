# Tasks

## 1. Documentation truth

- [ ] 1.1 Correct README module inventory, per-adapter pins, shipped features, OpenAPI status, archived hardening link, and task targets against current sources. Preserve explicit compatibility limitations.
- [ ] 1.2 Correct architecture §4.3 and §5 adapter roles and PostgreSQL dependencies. State separately that service wiring is guidance and the examples rule enforces example imports. Leave §4.2b to `repair-native-run-limits`.
- [ ] 1.3 Mark the `v1.0.0` changelog entry as a retired local draft. Remove its fabricated release link. Verify later publication before updating compare links. Correct the overview's M2 identity using ADR-0173 and derive the ADR inventory from actual files.
- [ ] 1.4 Replace the nil-model smoke snippet with a link to `examples/quickstart/main.go`. Correct the example catalog row against the assertions in `TestQuickstartOffline`.

## 2. Example import boundary

- [ ] 2.1 Enforce [the examples import rule](acceptance.md) in the examples lint leg. Permit an example's own subpackages and `examples/testinfra`, but reject root `internal` and sibling examples.
- [ ] 2.2 Add durable fixtures and named tests that exercise the actual lint configuration. Assert acceptance of self and shared-helper imports and rejection of root-internal and sibling imports. Wire an inventory check into `task lint`. Include a new sibling fixture so a new example cannot silently escape enforcement.

## 3. Ownership and regressions

- [ ] 3.1 Consolidate breaker and fallback failover classification in `std/route` without changing class, wrapped-error, or first-chunk behavior. Document `ModelError.Retryable` by its actual class set. Preserve the separate `std/retry` rule.
- [ ] 3.2 Derive `RequirePrompts` lookups from one `chains.PromptFields` enumeration per call. Preserve refusal of empty and unknown fields. Test every field, including set and empty `TitleInstruction`, and assert the consumer and field names in errors. Correct `std/prompts.go` documentation without changing middleware output.
- [ ] 3.3 Implement the approved internal default baseline and `std.DefaultToolDefaults` policy with preset wiring. Preserve standalone `NewTool`, the public `outputs.DefaultMaxOutput` constant, and explicit overrides. Test all effect timeouts, output cap resolution, overrides, and preset policy independently.

## 4. Verification and closure

- [ ] 4.1 Check every revised documentation claim against its source and resolve every changed local link. Verify any remote publication claim separately from local tags.
- [ ] 4.2 Run the named examples lint fixtures and targeted route, retry, prompt, tool, output, and preset tests. Record named passing test cases and assertions. Run `task examples:test`.
- [ ] 4.3 Run `task lint`, `task spec`, and `task test`. Record skipped or blocked legs and their prerequisites. Do not mark closure complete on a zero-test result.
- [ ] 4.4 Record the landed boundary and ownership changes in `CHANGELOG.md`. Preserve tracked and local user content. Do not delete scratch packages or `yield` as incidental cleanup.
