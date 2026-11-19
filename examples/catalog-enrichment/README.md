# catalog-enrichment

A marketplace batch enriching product descriptions through the provider
batch path. One scripted model plays the flow: it submits one enrichment
batch through a suspending tool, the run parks with `AwaitingBatch` under a
single-use token, the delivered batch result completes the run with a
closing turn, and a recipe quality pass over the delivered products
extracts per-product claims with `flow.Extract`, reduces them with
`flow.MapReduce` and scores the digest with `flow.Judge`. Around that core
the example shows four governance seams working together offline: batch
admission classes, a frozen rollout flag evaluated per tenant, a live kill
switch consulted before the protected effect, and the audit trail both
decisions leave.

No network, no daemon, no filesystem: every store is a memory store, the
model is a scripted replay, the tools are doubles.

## Run it

```
go -C examples run ./catalog-enrichment
```

The run submits the batch, parks on `AwaitingBatch`, resumes with the
delivered batch result and prints the closing text plus the quality pass:
the reduced digest and the judge's score.

## Test it

```
go -C examples test -short -run '^TestCatalogEnrichmentOffline$' ./catalog-enrichment
```

One test, four subtests: `awaiting-batch-suspension`,
`batch-admission-limits`, `frozen-rollout-flag-per-tenant`,
`live-kill-switch`.

## Requirements → scenario ids

| Requirement | Scenario id | Owning subtest | Example reaches it |
| --- | --- | --- | --- |
| Batch submit suspends the run with `AwaitingBatch` and resumes once | no id of its own | `TestCatalogEnrichmentOffline/awaiting-batch-suspension` | Yes: suspension event, checkpoint persisted under the token, `Deliver` resume completes, token consumed afterwards. Not asserted: checkpoint replay on another pod |
| Batch admission class bounds one turn's tool calls | no id of its own | `TestCatalogEnrichmentOffline/batch-admission-limits` | Yes: the same 120-call turn is refused under `types.BatchLimits` with a refusal matching `types.ErrBatchOverrun` or `types.LimitExceededError{Limit:"MaxToolCalls"}`, and the refused run executed zero calls; the turn is admitted under `types.AgenticLimits` with all calls executed. Not asserted: partial execution — the refusal runs nothing |
| Frozen rollout flag resolves per tenant | no id of its own | `TestCatalogEnrichmentOffline/frozen-rollout-flag-per-tenant` | Yes: two stacks pin divergent arms — the marketplace stack `control`, the boutique-eu stack `treatment` — one run per tenant, and each run's `run.started` record carries its own tenant, variant and release identity. Not asserted: sticky targeting across re-runs and `ErrFlagDrift` replay refusal |
| Live kill switch denies the protected effect | no id of its own | `TestCatalogEnrichmentOffline/live-kill-switch` | Yes: `GOHAN_FLAG_ENRICHMENT.PUBLISH=true` denies the submit with audit deny records, the flag flipped back lets the same call pass with an allow record. Not asserted: the `AwaitingControl` control-wait suspension on a stale or default evaluation |
| `pool/day` budget pool | no id of its own | — | No: blocked leg, see below |
| Quality judge over enriched copy | no id of its own | `TestCatalogEnrichmentOffline/awaiting-batch-suspension` | Yes: after the resume, `flow.Judge` scores the reduced digest against the rubric on a [0, 1] scale over the same scripted model, and the subtest asserts the judge's decision value and confidence |
| Per-product extraction reduced across the batch | no id of its own | `TestCatalogEnrichmentOffline/awaiting-batch-suspension` | Yes: `flow.Extract` pulls each delivered product's claims and `flow.MapReduce` reduces them in input order; the subtest asserts the SKU order and the claim count |

## Public paths the example calls

- `gohan.Build` with `std.Defaults`, `gohan.WithStores`, `gohan.WithModels`,
  `gohan.WithLimits`, `gohan.WithFlags`, `gohan.WithFrozenFlags`,
  `gohan.WithReleaseIdentity`, `gohan.WithNativeAgent`.
- `gohan.NativeSpec` with `Decider` (allow-on-the-record policy that appends
  `stores.AuditToolDecision` records) and `LiveControl`
  (`stdflags.Control.Check`; the conversation installs it through
  `permission.Gate` with the `stdflags.GateCheck` option shape).
- `gohan.NewNativeConversation` with `gohan.WithConversationRuns`,
  `gohan.WithConversationEventLog`, `gohan.WithConversationCheckpoints`;
  `Conversation.Send` and `Conversation.Resume`.
- `gohan.SuspendTool(types.AwaitingBatch, payload)` from the submit tool
  and `gohan.Deliver(data)` on the resume side.
- `types.BatchLimits` and `types.AgenticLimits` as the admission classes
  under `gohan.WithLimits`.
- `stdflags.NewProvider` (static values with `GOHAN_FLAG_<KEY>` env
  overrides), `stdflags.Control` as the live kill evaluator,
  `Stack.Flags()`, `Stack.FrozenFlags()`.
- `std/flow` recipes over the same stack and scripted model:
  `flow.Extract[Out]` per delivered product, `flow.MapReduce` to reduce the
  per-product claims in input order, `flow.Judge` to score the digest
  against the rubric.
- Memory stores from `core/stores`: session log, audit log, runs, event
  log, checkpoints.
- `std.ExplainHandler(stack)` for the `explain` subcommand.

## Fixtures

- `catalogScript` in `fixtures.go`: the scripted `types.Model` that replays
  fixed chunk turns; the request decides which turn comes next, so one
  model instance serves every session, the resumed run and the recipe
  calls. The recipes reach it through the `gohan_respond` fallback tool:
  the rubric request answers the judge score, every other recipe request
  answers the claims of the product the input names.
- `submitBatchTool`: the only side-effect tool. Its call returns
  `gohan.SuspendTool(types.AwaitingBatch, "batch-1001")`, which parks the
  run instead of finishing the turn.
- `enrich_product`: a `gohantest.NewFakeTool` double with a canned result;
  each stack builds its own double, so the recorded calls never leak
  between stacks, and the admitted batch is counted per stack.
- `auditedDecider` and `auditedKill`: the policy fixtures that append
  allow and deny `tool.decision` records to the memory audit log.
- The flags provider ships `enrichment.publish: false` and
  `catalog.enrichment.variant` pinned per stack: `control` by default,
  `treatment` for the boutique-eu arm; the frozen class declares the
  variant; the release identity is `enrich-2026.46` with the variant flag.
- The kill flip travels only through the environment variable, never
  through the provider map: `stdflags.NewProvider` copies its map at
  construction and re-reads `GOHAN_FLAG_<UPPER-KEY>` on every evaluation.
  Every subtest that evaluates the kill key pins it with `t.Setenv` first,
  so no host environment leaks in.
- The fixture principal is the marketplace enrichment worker with session
  read and write scopes, so the resume ownership check passes for the
  originator; `fixturePrincipalFor` builds the same worker for any tenant.

## `explain`

```
go -C examples run ./catalog-enrichment explain
```

Prints the resolved configuration of the `catalog_enrichment` flow exactly
as `std.ExplainHandler` serves it: no provider call runs and no run budget
is spent. The output is indented JSON when stdout is a terminal.

## Blocked legs

| Leg | Why blocked | Unblock condition |
| --- | --- | --- |
| `pool/day` budget pool | Ships only in `adapter/redis` and needs a reachable Redis, which this example's offline design forbids | A reachable Redis for `adapter/redis.Pool`, or a memory-backed pool breaker |
