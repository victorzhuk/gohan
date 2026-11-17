# Proposal

## Why

The example catalog at `docs/design/scenarios.md` §9.1 names twelve examples. Seven ship (`quickstart`, `excursions`, `kafka-refunds`, `temporal-travel`, `camunda-invoice`, `data-analyst`, `research-report`); five have no directory under `examples/`: `support-triage`, `invoice-extraction`, `ops-agent`, `pr-review` and `catalog-enrichment`. The catalog rule at `docs/design/scenarios.md:198` requires every example to run offline from cassettes and fixtures through `task examples:test` and, once live, in the scheduled workflow, and requires each example's README to state the spec requirements it covers. Neither half holds for the five missing rows, and no scheduled workflow exists: `.github/workflows/` holds only `ci.yml` and `performance.yml`, and no workflow carries a `schedule:` trigger.

The five rows are not new capability. Each composes requirements that other specs already declare; each exercises the recipes the `m4-flow-recipes` change ships and, for some rows, the skills, flags, decider and release surfaces shipped or scheduled alongside. `support-triage` is also the carrier of the live Kafka leg that has stayed blocked since M3.

The three `performance.live-*` scenario rows (`performance.live-kafka-refunds-under-load`, `performance.live-temporal-travel-under-load`, `performance.live-camunda-invoice-under-load`) keep their M3 deferral and their blocked admission. This change owns the live-workflow leg that would exercise them; it does not re-register them, does not lift their deferral and does not claim any of them passing.

## What Changes

- Five example directories land under `examples/`, one per missing catalog row: `support-triage`, `invoice-extraction`, `ops-agent`, `pr-review`, `catalog-enrichment`.
- Each example carries a runnable service, fixtures, a scripted-model offline acceptance test named `Test<Example>Offline`, an `explain` endpoint, and a README whose requirement map states the capability requirements it covers and the subtest that owns each.
- The `examples` module lint configuration (`examples/.golangci.yml`) already applies to every directory in the module; the new examples inherit the raw-`context.WithValue` ban the existing examples carry.
- `Taskfile.yml` `examples:run` extends its `DIRS` list with the five new names so the runnable mains are exercised offline.
- `.github/workflows/live.yml` is added: a `schedule:` cron trigger plus `workflow_dispatch`, never pull requests and never pushes. It runs the provider-live and live-engine legs of the examples and the three load legs the catalog names.
- Blocked admission is recorded for the three live load legs (external engine infrastructure absent), the provider-live legs of every example (no provider credentials in the repository or in CI) and the Jev live leg (no official Jev API). Every such leg stays unchecked and names its exact unblock condition.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. This change carries no spec delta, so `skip_specs: true` is set.

The five examples add no normative rule to any capability. Every requirement they exercise is already declared by the spec that owns it: the recipes by `flow`, deferred discovery and compaction by `context`, the refund-dispute reading by `skills`, the kill switch by `flags`, the shadow challenger and eval gate by `release`, the decider by `decider`, and the client and egress rules by `interop`. The composition itself is already governed by the catalog rule at `docs/design/scenarios.md:198`, which is a design constraint rather than a capability requirement. The live workflow is build plumbing: a trigger, jobs and secret bindings carry no capability contract, and the live legs that cannot run are recorded as blocked admissions in this change's `tasks.md`, not as a requirement. Adding a per-example capability requirement here would duplicate the composition rule the catalog already states and the M2 `research-report` requirement already shows (`openspec/specs/context/spec.md:383` binds composition, not behavior), so no delta is authored and the manifest carries `skip_specs: true`.

## Impact

Implementation adds five directories under `examples/` and one workflow file, and extends the `examples:run` variable in `Taskfile.yml`. It changes no `core/**`, `std/**` or `adapter/**` source. The five examples require the recipes from `m4-flow-recipes` and, per row, the skills, flags, decider, release and interop surfaces listed in `design.md`; the `examples` module requires the root module, so its `go.mod` pin advances at admission, not at authoring.

One ADR, `docs/adr/0202-example-processes.md`, records the example set, the offline acceptance floor and why the live legs cannot be evidenced in this change. No frozen port method changes, and no scenario id is registered.
