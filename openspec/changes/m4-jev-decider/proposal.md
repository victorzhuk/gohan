# Proposal

## Why

`openspec/specs/decider/spec.md:27` names Jev as one of the implementations of the `Decider` port, `docs/design/adapters.md:56-58` states the mapping the adapter must implement, and `docs/design/architecture.md:167` schedules `adapter/jev` as `m4-jev-decider`. The port itself is frozen and already shipped.

Facts verified in the worktree:

- The port exists and does not move: `types.Decider[S, D any]` with `Decide(ctx context.Context, state S) (Decision[D], error)` and `Decision[D]{Value D; Confidence float64}` (`core/types/decider.go:5-16`). Its comment states that errors fail closed at the call site.
- The adapter does not exist. No `adapter/jev` directory and no `use ./adapter/jev` entry exist in `go.work`, and `docs/design/architecture.md:124` records `adapter/jev` as a scheduled role with no module.
- The contract is described but unbuilt: "`adapter/jev` implements `Decider[S, D]`: marshals `S` as state, requests output typed by `D`'s schema, maps returned probability to `Confidence`. Primary uses: router, permission gate, guards. Transport pending." (`docs/design/adapters.md:56-58`).
- The schema machinery the mapping names is shipped: `types.SchemaBuilder.Schema(in reflect.Type) (json.RawMessage, error)` (`core/types/tool_schema.go:61`) derives a JSON schema by reflection over the tag vocabulary recorded in ADR-0106.
- The transport is unavailable. No official Jev API documentation, endpoint or client exists in this repository or elsewhere reachable from it. This is the blocking admission for every live row below.
- The example that would exercise this decider permits an alternative: the `support-triage` catalog row states "classify (Jev or LLM decider)" (`docs/design/scenarios.md:184`).

The decider surface is the last unbuilt user of the `Decider` port. Its contract can be specified, implemented and proven offline; only the wire transport needs an external fact that does not exist yet.

## What Changes

- Add the Go module `adapter/jev` (`github.com/victorzhuk/gohan/adapter/jev`), a separate module mirroring the other adapters, with one `use` line in `go.work` and its legs in the explicit module lists in `Taskfile.yml`.
- Implement `types.Decider[S, D]` over it: marshal `S` as the state sent to the provider, derive `D`'s schema through `types.SchemaBuilder.Schema`, request output typed by that schema, and map the returned probability onto `Decision.Confidence` in `[0, 1]`.
- Fail closed on every non-answer: transport failure, non-success response, missing or out-of-range probability, and a body that does not match `D`'s schema each produce an error, never a zero-value or partially-filled `Decision`. The caller's fail-closed rule (`openspec/specs/decider/spec.md:35-40`) then applies unchanged.
- Record the `gohan.decide` span naming the decider, the confidence and the consulting step, matching the existing observability requirement (`openspec/specs/decider/spec.md:47-50`). No new metric name and no new span convention.
- Author cassette-shaped wire fixtures for the request and response envelope so the transport is a client swap under the frozen adapter surface rather than a redesign.
- Keep the live transport a blocked admission. No official Jev API documentation or endpoint exists, so every task that needs a live Jev call stays unchecked with the unblock condition "official Jev API documentation and endpoint supplied". The `support-triage` example uses the LLM decider path until then, which its catalog row permits.
- Carry a two-requirement `decider` delta: the adapter contract and the rule that a failed call is not a decision.

Existing scenarios, ids and error classes are unchanged. No port method, stored shape or error class is added; the change is one new adapter module plus a spec delta.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `decider`: the `adapter/jev` implementation contract (schema-typed output, probability to `Confidence`, observable decider) and the rule that a transport or validation failure never becomes a decision.

## Impact

Affected code: a new module `adapter/jev` (its `go.mod`, the client seam, the `Decider` implementation, the schema-typed answer validation and the cassette fixtures), `go.work` (one `use` line) and `Taskfile.yml` (the Jev legs in the explicit module lists). No `core`, `std` or existing adapter code changes; the frozen `Decider` method set and `Decision` shape do not move (`docs/design/compatibility.md`).

Dependencies: the shipped `Decider` port and `Decision` type (`core/types/decider.go`), the shipped schema builder (`core/types/tool_schema.go:61`) and the shipped telemetry convention for the `gohan.decide` span.

Unmet admission: no official Jev API documentation, endpoint or client exists, so no live call can be made or evidenced while authoring or at first apply. The live transport rows are authored and reviewed, stay unchecked, and name their exact unblock condition; the cassette-shaped fixtures cover the envelope offline.

One ADR, `docs/adr/0201-jev-decider.md`, records the contract, the fail-closed rule and the blocked admission. No other ADR is amended.
