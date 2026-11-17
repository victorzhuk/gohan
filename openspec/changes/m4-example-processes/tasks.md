# Tasks

Risk depth: existing-service-strict. This change registers no scenario id: the examples carry none, and the catalog acceptance is `task examples:test` plus a README requirement map per example (`docs/design/scenarios.md:198`). The three `performance.live-*` rows keep their M3 deferral and are owned here only as the live-workflow leg that keeps them blocked. A task is done only when its listed subtests pass offline and `task lint`, `task spec` and `task test` are green. Every blocked leg stays unchecked and names its exact unblock condition.

## 1. Contracts

- [ ] 1.1 Record that this change carries no scenario id and no spec delta, and confirm the manifest. `skip_specs: true` stands because every requirement the examples compose is declared by a capability spec and no normative rule is missing; the composition acceptance is the catalog rule. The three `performance.live-*` ids (`performance.live-kafka-refunds-under-load`, `performance.live-temporal-travel-under-load`, `performance.live-camunda-invoice-under-load`) stay `deferred_to: M3` and are not re-registered. Verify `openspec validate m4-example-processes --strict` and that `task spec:types` regenerates `docs/design/types.md` with no churn.
  Acceptance: strict validation green; no new entry in `openspec/scenarios.json`; the types index byte-stable; the three live ids unchanged in rank and deferral.
- [ ] 1.2 Freeze the example layout and the acceptance floor, reviewed against the frozen design decision 13 and the catalog. Confirm for each of the five directories the four files (`main.go`, `fixtures.go`, `main_test.go`, `README.md`), the `Test<Example>Offline` test name, the README `Requirements → scenario ids` table, the inherited `examples/.golangci.yml` rule and the `Taskfile.yml` `examples:run` `DIRS` extension; confirm `live.yml`'s trigger contract (`schedule:` and `workflow_dispatch` only).
  Acceptance: layout, test names and README map match `design.md` *Frozen contracts*; the trigger contract names no `pull_request` and no `push`; no port method or shipped signature changes.

## 2. Behavior

Each example ships one directory and one offline acceptance test. A group is one example or the workflow; the subtests are named, not id-bearing, because the examples register no id.

- [ ] 2.1 `support-triage` — ticket intake from a Kafka topic: classify (the LLM decider path, with the Jev path wired and its live leg blocked) → route → extract entities → draft reply → judge/refine, with refunds as `SideEffect` under `Ask`, the `skills` refund-dispute procedure, `taint` on customer data to email, and `context` compaction on long threads.
  Acceptance: `TestSupportTriageOffline` green offline; subtests cover idempotent consumption via journal fingerprints, confidence escalation, batch admission versus interactive, and approval expiry with the pending cap; the README map cites `flow`, `context`, `skills`, `decider` and `taint` requirements with their owning subtests.
- [ ] 2.2 `invoice-extraction` — PDFs as `File` blocks; `Extract[Invoice]` with constrained or validate/repair output; read-back against a mock ERP; booking through `CompleteTx`; nightly batch via the provider batch API.
  Acceptance: `TestInvoiceExtractionOffline` green offline; subtests cover the fidelity matrix with `AllowDrop`, the structured-output modes, same-transaction journaling and `AwaitingBatch` suspension; the README map cites `structured-output`, `stores` and `suspension` requirements with their owning subtests.
- [ ] 2.3 `ops-agent` — internal chat-ops bot: read-only `kubectl`-style CLI through `tool/exec`, untrusted MCP tools deferred and effect-capped, restarts gated by approval, per-principal scopes, audit reconstruction for an incident, `flags` kill switch.
  Acceptance: `TestOpsAgentOffline` green offline; subtests cover `tool/exec` safety, tool policy and the pinned manifest, scopes and identity, `Reconstruct`, `MaxPendingApprovals` and the kill switch; the README map cites `tools`, `taint`, `identity`, `flags` and `interop` requirements with their owning subtests.
- [ ] 2.4 `pr-review` — review a diff: `MapReduce` over hunks → `Judge` with a rubric → summary; everything `ReadOnly`; runs in CI against cassettes.
  Acceptance: `TestPRReviewOffline` green offline; subtests cover that read-only tools pay nothing, `Strict` replay with a pinned version, tolerance-band evals, `pass@k`/`pass^k` and version-drift detection; the README map cites `release` and `flow` requirements with their owning subtests.
- [ ] 2.5 `catalog-enrichment` — marketplace batch: product descriptions through the provider batch API, a quality judge, a kill switch, `pool/day` budget and batch admission, a frozen rollout flag per tenant.
  Acceptance: `TestCatalogEnrichmentOffline` green offline; subtests cover `AwaitingBatch`, the `pool/day` budget and batch admission, the frozen rollout flag per tenant and the live kill switch; the README map cites `flags`, `limits` and `flow` requirements with their owning subtests.
- [ ] 2.6 `.github/workflows/live.yml` — scheduled live workflow. Add the `schedule:` cron and `workflow_dispatch` triggers; add the provider-live job per example that needs a credential and the live-engine job for the three load legs and the Jev live leg; guard every job that needs a secret or an engine so it skips cleanly when the prerequisite is unset.
  Acceptance: the workflow parses; its trigger block contains `schedule:` and `workflow_dispatch` and no `pull_request` and no `push`; each credential- or engine-bound job carries an `if:` guard keyed to a named secret or engine; no credential value lands in the tree.
- [ ] 2.7 Extend `Taskfile.yml` `examples:run` `DIRS` with `support-triage invoice-extraction ops-agent pr-review catalog-enrichment` and confirm `task examples:run` exercises each new main offline.
  Acceptance: `task examples:run` runs all twelve mains offline with a bounded timeout and exits zero.

Blocked legs, unchecked, each naming its unblock condition. None is claimed passing:

- [ ] 2.8 Provider-live legs of every example. Blocked: no provider credential exists in the repository or in CI. Unblock: provider credentials supplied to the repository secret store and bound in `live.yml`.
- [ ] 2.9 `performance.live-kafka-refunds-under-load`. Blocked since M3: no reachable Kafka broker in the repository, in CI or in this change. Unblock: a reachable Kafka broker, its version pinned in the evidence of the first admitted run.
- [ ] 2.10 `performance.live-temporal-travel-under-load`. Blocked since M3: no reachable Temporal server. Unblock: a reachable Temporal server, its version pinned in the evidence of the first admitted run.
- [ ] 2.11 `performance.live-camunda-invoice-under-load`. Blocked since M3: no reachable Camunda/Zeebe broker. Unblock: a reachable Camunda/Zeebe broker, its version pinned in the evidence of the first admitted run.
- [ ] 2.12 Jev live leg. Blocked: no official Jev API documentation or endpoint exists. Unblock: official Jev API documentation and endpoint supplied.

## 3. Integration

- [ ] 3.1 Run the offline acceptance floor and the crash and race checks over the new examples. Retain assertion-level evidence, process deadlines and worker bounds.
  Acceptance: `task examples:test` and `task examples:run` green offline across all twelve catalog examples; the `support-triage` at-least-once subtest survives a simulated redelivery; `go -C examples test -race -short ./support-triage/ ./invoice-extraction/ ./ops-agent/ ./pr-review/ ./catalog-enrichment/` green with bounded workers.
- [ ] 3.2 Verify `task lint`, `task spec`, `task test` and `task api:check` after inspecting wrappers, and add the `[Unreleased]` changelog entry for the five examples and the scheduled workflow.
  Acceptance: all four targets green on the merged tree; the changelog entry covers `support-triage`, `invoice-extraction`, `ops-agent`, `pr-review`, `catalog-enrichment` and `.github/workflows/live.yml`; no live leg is recorded as passing.
