# Tasks

Risk depth: existing-service-strict. Scenario ids are proposed at authoring time and registered at implementation time (ADR-0171). A task is done only when its listed scenario ids pass and `task lint`, `task spec` and `task test` are green.

**Blocking fact for every live task.** No official Jev API documentation, endpoint or client exists in this repository or reachable from it. Tasks marked **blocked** MUST stay unchecked until a live Jev call is observed; they are reported blocked, never reported passed. A blocked task is still authored and reviewed: its shape, evidence line and unblock condition are stated, so the work starts the moment official documentation and an endpoint exist.

## 1. Contracts

- [ ] 1.1 Register the delta's ids in `openspec/scenarios.json` as proposed with `origin: m4-jev-decider` and `deferred_to: "M4"`; regenerate `docs/design/types.md`; sync the `decider` delta into the main spec. Verify `openspec validate m4-jev-decider --strict` and `task spec:types`.
  Acceptance: `decider.jev-schema-validated` and `decider.jev-failure-closed` registered with the child slug and `deferred_to: "M4"`; strict validation green; the types index regenerated without unrelated churn.
- [ ] 1.2 Freeze the adapter's exported shapes and the wire envelope against the frozen contract: the module surface (constructor and options), the state marshalling, the schema derivation through `types.SchemaBuilder.Schema`, the probability-to-`Confidence` mapping, the typed sentinel errors and the span name. Verify review against `openspec/specs/decider/spec.md` and `core/types/decider.go` with no frozen-contract change.
  Acceptance: shapes match the change's *Frozen contracts* section and `docs/design/types.md`; no port method added; the `Decider` method set and the `Decision[D]` fields are unchanged.

## 2. Behavior

- [ ] 2.1 Implement and prove `decider.jev-schema-validated`: marshal `S` as the state, derive `D`'s schema once at construction, request output typed by that schema, decode a matching answer into `D`, and set `Confidence` to the returned probability in `[0, 1]`; record the `gohan.decide` span naming the `jev` decider.
  Acceptance: `decider.jev-schema-validated` passes as an exact-id acceptance subtest over a recorded response fixture, asserting the decoded value, the confidence and the span's decider name.
- [ ] 2.2 Implement and prove `decider.jev-failure-closed`: return a typed error and no `Decision` on transport failure, a non-success status or malformed response, a body that does not match `D`'s schema, and a probability that is missing, non-numeric or outside `[0, 1]`.
  Acceptance: `decider.jev-failure-closed` passes as an exact-id acceptance subtest across every failure path, asserting an error and a zero-value `Decision` is never returned.
- [ ] 2.3 Author the cassette-shaped wire fixtures for the request and response envelope and the offline harness that drives both scenarios above from them, so the transport is a client swap under the frozen seam.
  Acceptance: the fixtures cover a matching answer and each failure path; `go -C adapter/jev test ./...` runs both scenarios with no network access.
- [ ] 2.4 **(blocked: no official Jev API documentation, endpoint or client exists)** Implement the provider client behind the seam and prove a live call: `Decide` against a real Jev endpoint returns a schema-valid value whose probability becomes `Confidence`, and the recorded envelope matches the documented shape. Record the observed endpoint, API version and envelope in the lane notes.
  Acceptance: a live `jev` `Decide` is observed; the recorded envelope is reconciled against official documentation.
  Unblock condition: official Jev API documentation and endpoint supplied.

## 3. Integration

- [ ] 3.1 Run the assigned scenarios — `decider.jev-schema-validated` and `decider.jev-failure-closed` — plus a fail-closed check under a transport failure and a race check on concurrent `Decide` calls with a bounded worker count. Retain assertion-level evidence, process deadlines and worker bounds.
  Acceptance: both ids pass; concurrent `Decide` calls are race-free under `go test -race` with bounded workers; every failure path asserts an error rather than a decision.
- [ ] 3.2 Verify `task lint`, `task spec`, `task test` and `task api:check` after inspecting the wrappers, and add the `[Unreleased]` changelog entry for the shipped offline behavior.
  Acceptance: all four targets green; the changelog entry covers the `adapter/jev` contract, the fail-closed rule and the blocked transport.

## Ownership and sequencing

The live transport is owner-supplied closure material: it needs official Jev API documentation and an endpoint, neither of which exists. The repository-side half — the module, the `Decider` implementation, the cassette-shaped fixtures and the two scenarios — is authored and proven offline, so the live pass is a run against existing code rather than new authoring. Start with task 1.1; the two scenarios gate 3.2.

Package check: `openspec validate m4-jev-decider --strict`. This check validates the planning artifacts only. It supplies no external acceptance or provider evidence.
