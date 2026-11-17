# Design

## Context

The M4 umbrella freezes this child as row 12 of its table: five catalog examples, the scheduled live workflow, the blocked-admission live legs and the exit reconciliation, governed by ADR-0202, depending at implementation on children 1, 2, 4, 5, 6, 7 and 11.

`docs/design/scenarios.md` §9.1 names twelve examples. Seven ship today; the five this change authors are `support-triage`, `invoice-extraction`, `ops-agent`, `pr-review` and `catalog-enrichment`. The catalog rule at `docs/design/scenarios.md:198` states the acceptance: every example runs offline from cassettes and fixtures through `task examples:test`, and once live in the scheduled workflow; each README states which spec requirements it covers. The catalog header at `docs/design/scenarios.md:181` requires each example to be a runnable service under `examples/` with fixtures, mock enterprise APIs, replay cassettes, an acceptance test per listed scenario and an `explain` endpoint.

Shipped structure the new examples follow, read from the tree:

- `examples/quickstart/` — `main.go` (package `main`, an offline `Run` entry point plus `main`), `main_test.go` and a scripted model that replays fixed chunks; no network and no keys.
- `examples/research-report/` — `main.go`, `fixtures.go`, `main_test.go`, `README.md`; the README carries a `Requirements → scenario ids` table whose every row cites the subtest that owns it, and a run, a test and a "reconstructed nothing" section.
- `examples/kafka-refunds/` — `main.go`, `fixtures.go`, `main_test.go`, `README.md`; the test `TestKafkaRefundsOffline` holds one subtest per scenario id, named exactly the id.
- `examples/go.mod` — a separate module `github.com/victorzhuk/gohan/examples` that requires the root module; the new examples live in it.
- `examples/.golangci.yml` — the module lint configuration, `forbidigo` banning raw `context.WithValue`; the project calls this the examples' rule for the transport-only identity seam (`openspec/specs/identity/spec.md:99`, `openspec/changes/archive/2026-10-07-m1-identity-detach/design.md:21`). It applies to every directory in the module, so a new example inherits it without its own file.
- `Taskfile.yml` — `examples:test` runs `go -C examples test -timeout 2m -short ./...`; `examples:run` iterates a `DIRS` list of the shipped mains; the CI `test` job runs `task examples:run`.
- `.github/workflows/ci.yml` — `on: push` to `master` and `pull_request`; jobs `spec`, `lint`, `test`, `security`, `api-check`, `release-verify`, `bench`. `.github/workflows/performance.yml` — `on: pull_request` only. Neither carries a `schedule:` trigger.

Live infrastructure and credentials: the three `performance.live-*` rows are blocked on external engines that exist neither in the repository nor in CI (`openspec/changes/archive/2026-11-16-m3-s3-loadtest/lane-report.md`, "Live-engine legs — blocked admission"): a reachable Kafka broker, a reachable Temporal server and a reachable Camunda/Zeebe broker. No provider credential is available to the repository or to CI. No official Jev API is documented, so its live transport is blocked (`m4-jev-decider`, ADR-0201).

## Goals

- Ship the five missing catalog examples as runnable, offline-testable services under `examples/`.
- Make each example state, in its README, the requirements it covers and the subtest that owns each, following the `research-report` map shape.
- Add the scheduled live workflow with a trigger contract that never runs on a pull request.
- Record every live leg that cannot run as a blocked admission with its exact unblock condition, and claim none of them passing.

Non-goals:

- No new capability and no spec delta; every exercised rule is declared elsewhere.
- No change to `core`, `std` or the adapters; the examples are consumers.
- No re-registration or deferral lift for the three `performance.live-*` rows.
- No provider credential, engine container or secret is added to the repository.

## Decisions

### 1. The five examples and their catalog rows

Each example is one directory under `examples/`, built from the row's "Real-world shape", "Recipes / flows" and "What it proves" cells (`docs/design/scenarios.md:184-194`).

| Example | Catalog recipes / flows | Exercises (catalog cell) | Recipes it needs from `m4-flow-recipes` | Other children it exercises |
|---|---|---|---|---|
| `support-triage` | `Classify`, `Route`, `Extract`, `Judge`/`Refine`, `Pipeline` | `skills` refund-dispute procedure, `taint` on customer data to email, `context` compaction on long threads | `Route`, `Pipeline`, `Judge`, `Refine` (and the compaction policy surface) | `m4-skills` (procedure), `m4-jev-decider` (the decider path; the LLM path runs meanwhile), `m4-evals-import` |
| `invoice-extraction` | `Extract`, `Pipeline` | fidelity matrix and `AllowDrop`, structured output modes, same-transaction journaling, `AwaitingBatch` | `Pipeline` | none beyond `m4-flow-recipes` |
| `ops-agent` | `agent`, `Route` | `taint` trifecta check with `Untrusted` MCP tools, `interop` client, `flags` kill switch | `Route` | `m4-openfeature-flags` (kill switch), `m4-httpapi` (client surface) |
| `pr-review` | `MapReduce`, `Judge` | `release`: shadow challenger and eval gate in CI | `Judge` | `m4-evals-import`; the shadow challenger itself shipped in `production-online-evaluation` |
| `catalog-enrichment` | `MapReduce`, `Judge`, `Extract` | `AwaitingBatch`, `pool/day` budget and batch admission, frozen rollout flag per tenant, live kill switch | `Judge` | `m4-openfeature-flags` (killed and frozen flags) |

The umbrella dependency row (children 1, 2, 4, 5, 6, 7, 11) is the union of these columns: `m4-flow-recipes` (the recipe-owning child, required by all five), `m4-skills`, `m4-evals-import`, `m4-openfeature-flags`, `m4-agui-transport`, `m4-httpapi` and `m4-jev-decider`. `m4-agui-transport` and `m4-httpapi` supply the streaming and REST surfaces the runnable services expose where a row's client is a transport; the recipe-owning child is the hard dependency and is named per example above.

### 2. Per-example layout

Every example carries exactly the shipped shapes:

- `main.go` — package `main` with a `Run(ctx, …)` entry point and a `main` that invokes it offline, following `examples/quickstart/main.go` and `examples/research-report/main.go`. The service exposes an `explain` endpoint per the catalog header.
- `fixtures.go` — the replay cassettes and mock enterprise APIs, following `examples/research-report/fixtures.go` and `examples/kafka-refunds/fixtures.go`. Fixtures are in-process; nothing reaches the network.
- `main_test.go` — the offline acceptance test `Test<Example>Offline`, one subtest per behavior the row's "What it proves" cell names, using a scripted model that replays fixed chunks.
- `README.md` — the run and test sections and the `Requirements → scenario ids` table, in the `research-report` form.

No per-example lint file. The examples module's `examples/.golangci.yml` covers every directory, so the raw-`context.WithValue` ban the existing examples carry applies to the new examples without a copied file.

### 3. README requirement map

Each README carries a table with the `research-report` columns:

| Requirement | Scenario id | Owning subtest | Example reaches it |

A row cites the capability spec requirement it covers and the owning subtest `Test<Example>Offline/<name>`. The five examples register no scenario id: the catalog acceptance is `task examples:test` plus the README map (`docs/design/scenarios.md:198`). Where a bound behavior has no registry id, the Scenario id cell reads "no id of its own", the convention `examples/research-report/README.md` uses. The map cites the requirement it exercises and never claims a live pass.

### 4. Offline acceptance floor

The floor is `task examples:test` green across all twelve catalog examples, offline, through `go -C examples test -timeout 2m -short ./...` (`Taskfile.yml` `examples:test`). A new example passes when its `Test<Example>Offline` runs with no network, no credential, no daemon and no container. The scripted model and the in-process fixtures make that possible, exactly as `quickstart`, `research-report` and `kafka-refunds` run today.

`Taskfile.yml` `examples:run` `DIRS` extends from the seven shipped names to include `support-triage`, `invoice-extraction`, `ops-agent`, `pr-review` and `catalog-enrichment`, so each new main is exercised offline by `task examples:run` and by the CI `test` job.

### 5. Scheduled live workflow

`.github/workflows/live.yml` is a new workflow. Its trigger contract:

- `on: schedule:` with one cron entry, `17 3 * * *` (daily),
- `on: workflow_dispatch:` for manual runs,
- no `pull_request` trigger and no `push` trigger. A live leg must never run on a pull request.

Jobs: a provider-live job per example that needs a provider credential, bound through `secrets`, and a live-engine job for the three load legs (`performance.live-kafka-refunds-under-load`, `performance.live-temporal-travel-under-load`, `performance.live-camunda-invoice-under-load`) plus the Jev live leg. Every job that needs a credential or an engine carries `if:` guards that skip cleanly when the secret is unset, so the workflow never fails on a missing prerequisite; a skipped leg is a blocked admission, never a pass. The workflow reads secrets only from the repository secret store; no credential lands in the tree.

### 6. Blocked admission

Every leg that cannot run in this change stays unchecked in `tasks.md` and names its exact unblock condition. None is claimed passing. The table is reproduced in `tasks.md` section 3 and the ADR.

### 7. No registry ids and no spec delta

The examples register no scenario id; the three `performance.live-*` rows keep their M3 `deferred_to` and are owned here only as the live-workflow leg that keeps them blocked. No normative rule is missing, so the manifest sets `skip_specs: true` and `proposal.md` states why:

- the recipes the examples compose are declared by `flow` and shipped by `m4-flow-recipes`;
- deferred discovery, guards and compaction are declared by `context`;
- the refund-dispute reading is declared by `skills`; the kill switch by `flags`; the shadow challenger and eval gate by `release`; the decider by `decider`; the client and egress rules by `interop`;
- the composition acceptance is the catalog rule at `docs/design/scenarios.md:198`, a design constraint;
- the workflow is CI plumbing with no capability contract, and the un-runnable legs are delivery state, recorded as blocked admissions rather than as requirements.

The M2 `research-report` example shows the same shape: its context requirement binds only the composition of rules other requirements declare (`openspec/specs/context/spec.md:383`). Five further composition-only requirements would restate that binding, so none is authored.

## Frozen contracts (task 1.2)

The contract is the layout and the acceptance floor. Nothing here adds a port method and nothing changes a shipped signature.

```
examples/<slug>/        one per catalog row: support-triage, invoice-extraction,
                        ops-agent, pr-review, catalog-enrichment
  main.go               package main: Run(ctx, …) + main, offline, explain endpoint
  fixtures.go           in-process cassettes and mock APIs; no network
  main_test.go          Test<Example>Offline, one subtest per listed behavior
  README.md             run/test sections + Requirements → scenario ids table
examples/.golangci.yml  module lint, inherited: raw context.WithValue banned
Taskfile.yml            examples:run DIRS gains the five names
.github/workflows/live.yml
                        on: schedule (17 3 * * *) + workflow_dispatch; no pull_request
```

Frozen rules:

1. **Offline first.** Every example's acceptance test runs with no network, no credential, no daemon and no container. A test that needs any of these is not the offline acceptance.
2. **No registry id.** The examples propose and register no scenario id. The catalog acceptance is `task examples:test` plus the README map.
3. **README map is load-bearing.** Each README cites the requirement it covers and the owning subtest; a renamed or removed subtest turns into a failing citation, not a stale claim.
4. **Trigger contract.** `live.yml` has `schedule:` and `workflow_dispatch` only; never `pull_request`, never `push`.
5. **Blocked admission.** A leg that cannot be evidenced stays unchecked and names its exact unblock condition. A blocked leg is never ticked, never skipped silently and never counted as passing (`m4/design.md`, Frozen contracts, item 5).
6. **No new source outside `examples/` and the workflow.** The change adds no `core`, `std` or adapter code; the `examples` module's dependency on the root module advances through its own `go.mod`, not through a source change.
7. **English and clean output.** Artifacts, code, comments and READMEs carry no tooling or process references.

## Risks

- **Cassette fidelity.** A scripted model can pass an offline test that a real provider fails. Mitigation: the README marks each row's live leg blocked, and no live pass is claimed.
- **Recipe availability.** The examples need `Route`, `Pipeline`, `Judge`, `Refine` from `m4-flow-recipes`; building an example before its recipe lands produces a stub. Mitigation: the umbrella orders `m4-flow-recipes` in wave 1, before this child.
- **Module pin.** `examples/go.mod` requires the root module at the shipped version; the new recipes are not in that version until admission. Mitigation: the pin advances at implementation admission, recorded in the child tasks.
- **Workflow drift.** A `schedule:`-only workflow that silently skips every job looks green. Mitigation: each skip is an explicit `if:` guard tied to a named secret or engine, and the blocked-admission table names the same prerequisites.
- **Duplicate composition requirements.** Encoding each example as a capability requirement would restate the catalog rule. Mitigation: `skip_specs: true`, with the reasoning in `proposal.md`.

## Migration Plan

No migration. Every addition is a new directory under `examples/` or a new workflow file; the `Taskfile.yml` change extends an existing variable list. No shipped example, source file or spec changes. At admission the `examples` module's root pin advances to the version carrying the recipes, the five directories and `live.yml` land, and the offline floor is verified through `task examples:test` and `task examples:run`. The three `performance.live-*` rows keep their M3 deferral; the provider-live, live-engine and Jev live legs stay blocked admissions.
