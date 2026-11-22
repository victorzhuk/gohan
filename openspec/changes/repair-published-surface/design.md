# Design

## Shape of the change

Correct the published documentation, enforce the existing architecture rule for example imports, and reconcile three duplicated owners. The lint check changes repository tooling, not a library capability.

## Decisions

1. **Source each documentation claim.** Derive module inventory from `go.work` and pins from adapter `go.mod` files. Verify adapter roles against implementations and status against the actual verification tool interface. Do not infer absence of planned work from the milestone number. Keep open compatibility limits visible.

2. **Keep release history distinct from current identity.** ADR-0173 records `v0.2.0` as published at its decision date and retires the local `v1.0.0` drafts. Mark the draft without a release link. Verify any later root tag and its publication before calling it published or constructing a comparison link. Preserve other historical changelog entries. Correct the overview's M2 row to the identity recorded by ADR-0173, not a later version. Derive the ADR inventory from existing files without assuming every number is present.

3. **Link the executable smoke path.** Replace the nil-model snippet with the quickstart path. Describe only behavior witnessed by `TestQuickstartOffline`: streamed output, assistant message, terminal event, and session history persistence. The example registers a scripted model and uses memory stores.

4. **Enforce example ownership per importing example.** Archived decision 14 states the intended boundary but its single deny list also denies imports within the same example. Adapt the rule rather than copying it verbatim. Scope sibling denials to each importing example. Permit its own subpackages and `examples/testinfra`. Deny root `internal` imports. Exercise positive and negative cases through the actual examples lint configuration, including a new sibling fixture. Do not claim this rule enforces service adapter wiring.

5. **Share only the existing failover predicate.** Breaker and fallback use one private class table for rate-limited, transient, and version-drift model errors. Preserve wrapped-error handling and post-chunk behavior. `ModelError.Retryable` reports rate-limited or transient classes. It is not `std/retry`'s same-endpoint policy, which retries only transient errors before the first chunk.

6. **Enumerate prompt fields once per validation.** `RequirePrompts` derives its lookup from `chains.PromptFields`. Keep refusal for unknown and empty names. Cover all declared fields, including `TitleInstruction`, and preserve consumer and field names in errors. `PromptMiddleware` retains its existing field subset. Describe the subset without implying `Version`, `Compaction`, or `TitleInstruction` are inserted by the middleware.

7. **Honor the approved default ownership exception.** Archived decision 13 permits a neutral immutable `internal/tooldefaults` baseline, including effect timeouts and one output-cap literal. `NewTool` retains its standalone defaults before a stack exists. `std/outputs.DefaultMaxOutput` remains a public constant backed by that baseline. Implement `std.DefaultToolDefaults` as the public policy with preset wiring, without global registration or a port change. Preserve explicit tool timeout and output overrides. Do not claim the current depguard forbids `std` from importing the internal leaf: `.golangci.yml` forbids adapter imports instead.

8. **Preserve unrelated content.** Do not remove `yield`, scratch packages, or local state. `.gitignore` affects Git, not `go list ./...`. If local Go packages affect verification, report the exact paths and use an authorized isolated checkout or a bounded package selection without changing user content.

9. **Separate architecture ownership.** This change owns the adapter matrix, PostgreSQL dependency line, and examples rule in `docs/design/architecture.md`. `repair-native-run-limits` owns §4.2b. Neither change invents the other's ADR number or edits its section.

## Risks and mitigations

- Per-example lint rules can miss a newly added example. Test rule coverage against the actual example directory inventory and include a fixture for an added sibling.
- A zero exit from a filtered test may mean no test ran. Require named passing test events and assertions for every targeted lane.
- A default ownership refactor can alter standalone or preset behavior. Test effect defaults, output cap, explicit overrides, and preset wiring independently.
- Local tags do not prove remote publication. Retain the dated ADR statement when remote publication evidence is unavailable.

## Verification

Check doc claims and links against their sources. Exercise the [lint fixtures](acceptance.md) and run `task examples:test`. Run targeted route, retry, prompt, output, tool, and preset tests with named passing cases. Close with `task lint`, `task spec`, and `task test`. Report unavailable prerequisites or skipped lanes rather than counting them as passes.
