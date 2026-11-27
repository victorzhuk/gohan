# Tasks

## 1. Contracts and decisions

- [ ] 1.1 Apply the tools, flow, suspension, stores and streams deltas. Register only the new IDs in section 6. Preserve inherited scenario origins and bindings.
- [ ] 1.2 Record ADR-0219, including its limited supersession of ADR-0145. Regenerate `docs/design/types.md` with `task spec:types`.

## 2. Tool contracts

- [ ] 2.1 Track `WithEffect` presence separately from its zero-valued `ReadOnly`. Migrate direct and factory-created tools. Preserve explicit risk in either option order.
- [ ] 2.2 Refuse `Succeeded` with non-nil `Error`. Preserve `Failed` with error and valid `ToolResult` pass-through. Update the tools Contract prose to match the modified requirement.

## 3. Conversation seams

- [ ] 3.1 Trust `RunForSession` liveness. Verify that a local-map candidate matches the returned run ID. Retain the `ByID` fallback for stores without the finder.
- [ ] 3.2 Remove the checkpoints store's ready-list assertion from direct `Resume`. Keep fenced runs leases, conditional token consumption and recovery listing. Update `docs/design/architecture.md` and ADR-0219.
- [ ] 3.3 Remove the stack argument from both graph constructors and enforce principal admission before `Invoke` drives either graph. Migrate `adapter/eino/einoflow/graph_test.go`, `adapter/eino/einoflow/resume_test.go` and `adapter/adkgo/adkflow/graph_test.go`. Update both adapter package `doc.go` files, `docs/design/scenarios.md` and the flow Contract table. Preserve nil-input guards. Exercise real authorized and denied graph invocations in both adapters.

## 4. Store contracts

- [ ] 4.1 Add `SessionLeaseProbe` to stores. Implement it on memory and PostgreSQL runs. Propagate probe errors through `Cancel` and `TakeOver` waits without a fallback or a second signal. Preserve the bool-only path, shadow behavior, deadline and caller cancellation behavior. Update the flow Contract's `Cancel` text to include probe failure and wait termination.
- [ ] 4.2 Use error-aware inspection in memory session delete, fork, erasure and workspace-cleanup claim. Use it in PostgreSQL delete, purge and erasure. Refuse on probe error. Add `RootRunID`, `ParentRunID`, `Depth` and `NoticeEndpoint` to the `Run` Contract block. Leave `SessionMeta` unchanged. Document finder and probe precedence in `docs/design/compatibility.md`.
- [ ] 4.3 Reject negative `WithStreamBuffer` through `Build`. Preserve omitted, zero and positive behavior and direct `NewStreamBuffer` semantics.

## 5. Closure

- [ ] 5.1 Run the targeted witnesses in section 6. Use a working PostgreSQL container for its full-tag lane. Do not treat a skipped database test as a pass.
- [ ] 5.2 Run affected package checks and the required specification and lint gates. Keep this row open until the gates pass.

## 6. Scenario ownership and witnesses

New registrations each have one owner:

| ID | Owner package | Targeted witness |
|---|---|---|
| `tools.effect-declaration-required` | `core` | Omitted effect fails naming the tool. Explicit `ReadOnly` succeeds. Test explicit risk before and after effect and a factory-created tool. |
| `tools.result-error-without-outcome-refused` | `core` | `Succeeded` with error fails. `Failed` with error passes through unchanged. |
| `flow.active-run-trusts-store-clock` | `core` | Finder's live result is authoritative. A local candidate with a different run ID is not accepted. A store without finder uses `ByID`. |
| `flow.eino-graph-principal-admission` | `adapter/eino/einoflow` | Construct and invoke a real runnable graph with a principal and verify its result. Without a principal, verify refusal before any node executes. |
| `flow.adk-graph-principal-admission` | `adapter/adkgo/adkflow` | Construct and invoke a real workflow graph with a principal and verify its result. Without a principal, verify refusal before any node executes. |
| `flow.cancel-wait-ends-on-context` | `core` | Through `Cancel`, distinguish caller cancellation during the wait from a cancellation error returned by lease inspection. |
| `suspension.resume-needs-token-operations-only` | `core` | Resume using a checkpoints store with token operations but no lister and a runs store with `CheckpointRuns`. Missing token or lease operations refuse before consuming the token. |
| `stores.lease-status-unavailable-refuses` | `core` | Through real `Cancel` and `TakeOver`, test live-to-absent success and probe-error refusal after one signal. Assert no bool fallback and no second signal. |
| `streams.negative-buffer-refused` | `core` | Exercise negative, omitted, zero and positive options through `Build`. Negative fails and the others retain their behavior. |

For both `Cancel` and `TakeOver`, distinguish caller cancellation during the wait from a cancellation error returned by the probe. Preserve the existing wait deadline. Migrate `cancelProbeRuns` in `core/conversation_cancel_shadow_test.go` so the new method records shadow and primary polls. Add a separate genuine bool-only runs fixture that does not embed a probe implementation. Exercise its live-to-absent path and retain shadow no-wait coverage.

With neither lease reader available, `Cancel` and `TakeOver` return after the existing signal and control transition without polling. Use a separate store fixture to exercise that path.

Preserve the inherited `tools.schema-from-tags`, `tools.untyped-args-rejected`, `tools.out-passthrough`, `tools.panic-recovered` and `tools.default-timeout` scenarios and their existing bindings.

Add ordinary regression tests in `core/stores` and `adapter/postgres` for live, absent and failed lease inspections and the affected session operations. PostgreSQL tests cover no rows, database failure and cancellation with a working database. Check bool-only compatibility separately. These tests do not add registry owners.
