# ADR-0202: Example set, offline acceptance floor and blocked live legs

Date: 2026-11-17
Status: Proposed (m4-example-processes)

## Context

The example catalog at `docs/design/scenarios.md` §9.1 names twelve examples. Seven ship under `examples/`; five rows have no directory: `support-triage`, `invoice-extraction`, `ops-agent`, `pr-review` and `catalog-enrichment`. The catalog rule at `docs/design/scenarios.md:198` requires every example to run offline from cassettes and fixtures through `task examples:test` and, once live, in the scheduled workflow, and requires each README to state the spec requirements it covers. No scheduled workflow exists today: `.github/workflows/` holds `ci.yml` (`on: push`, `pull_request`) and `performance.yml` (`on: pull_request`), and neither carries a `schedule:` trigger.

The three `performance.live-*` rows have been blocked since M3 on external engines that exist neither in the repository nor in CI (`openspec/changes/archive/2026-11-16-m3-s3-loadtest/lane-report.md`, "Live-engine legs — blocked admission"): a reachable Kafka broker, a reachable Temporal server and a reachable Camunda/Zeebe broker. No provider credential is available to the repository or to CI, and no official Jev API is documented, so its live transport is blocked (`m4-jev-decider`, ADR-0201).

The five examples compose rules that other specs already declare. The M2 `research-report` example established the shape: its context requirement binds only the composition and adds no behavior (`openspec/specs/context/spec.md:383`).

## Decision

### Example set

The five missing catalog rows ship as directories under `examples/`, each with `main.go` (a runnable offline service with a `Run` entry point, a `main` and an `explain` endpoint), `fixtures.go` (in-process cassettes and mock APIs), `main_test.go` (`Test<Example>Offline`, one subtest per listed behavior) and `README.md` (run and test sections plus a `Requirements → scenario ids` table). The layout follows `examples/quickstart/`, `examples/research-report/` and `examples/kafka-refunds/`. The examples module's `examples/.golangci.yml` covers the new directories without a copied file: the raw-`context.WithValue` ban the existing examples carry applies to them.

The five examples carry no scenario id. The catalog acceptance is `task examples:test` plus the README map (`docs/design/scenarios.md:198`). The three `performance.live-*` rows keep their M3 `deferred_to` and are not re-registered; this change owns the live-workflow leg that keeps them blocked.

### Offline acceptance floor

The floor is `task examples:test` green offline across all twelve catalog examples (`go -C examples test -timeout 2m -short ./...`), plus `task examples:run` exercising each new main offline. `Taskfile.yml` `examples:run` `DIRS` extends with the five new names. Every example's acceptance runs with no network, no credential, no daemon and no container.

### Scheduled workflow

`.github/workflows/live.yml` is added with a `schedule:` cron (`17 3 * * *`) and `workflow_dispatch`, and with no `pull_request` and no `push` trigger. It carries a provider-live job per example that needs a credential and a live-engine job for the three load legs and the Jev live leg. Every credential- or engine-bound job carries an `if:` guard keyed to a named secret or engine so it skips cleanly when the prerequisite is unset; a skipped leg is a blocked admission, never a pass.

### Why the live legs cannot be evidenced here

No live leg can be evidenced in this change. The provider-live legs have no credential in the repository or in CI; the three load legs have no reachable Kafka, Temporal or Camunda/Zeebe engine, which is the same blocker M3 recorded; the Jev live leg has no official API. Each stays unchecked in `tasks.md` and names its exact unblock condition. No live leg is claimed passing.

### No spec delta

`skip_specs: true` is set. Every requirement the examples exercise is declared by the capability spec that owns it, and the composition acceptance is the catalog rule, a design constraint. The workflow is build plumbing with no capability contract. No normative rule is missing, so no delta is authored.

## Consequences

- The catalog closes at twelve examples, all green offline through `task examples:test`; the offline floor rises from seven to twelve.
- The scheduled workflow exists with a trigger contract that never runs on a pull request. Live legs are present but reported blocked until their prerequisites exist.
- The three `performance.live-*` rows keep their M3 deferral; the gate floor does not move on their account.
- Reconstructed evidence is impossible to miss: each README marks the live leg blocked and the blocked-admission table names the missing prerequisite.
- A per-example capability requirement is deliberately not authored. A later reader who wants the composition encoded as a requirement must add it through a new change with a delta.

## References

- `docs/design/scenarios.md:181` — the catalog header: runnable service, fixtures, mock APIs, cassettes, one acceptance test per listed scenario, an `explain` endpoint.
- `docs/design/scenarios.md:184-194` — the five rows: shapes, recipes and what each proves.
- `docs/design/scenarios.md:198` — the catalog rule: offline through `task examples:test`, live in the scheduled workflow, README requirement map.
- `openspec/specs/context/spec.md:383` — the M2 example requirement that binds composition only.
- `openspec/specs/identity/spec.md:99` — the examples' rule banning raw `context.WithValue` outside the identity seam.
- `openspec/changes/archive/2026-11-16-m3-s3-loadtest/lane-report.md`, "Live-engine legs — blocked admission" — the M3 blocked admission for the three live load legs.
- `docs/adr/0201-jev-decider.md` — the Jev contract and its blocked transport.
- `openspec/changes/archive/2026-11-20-m4/design.md`, "Frozen contract decisions", item 13 — the frozen scope of this change.
