# support-triage — offline support-desk triage demo

A support desk triaging tickets from a topic: one ticket is classified
into `billing`, `technical` or `refund`, routed on the label, and on the
refund route the entities are extracted and a reply is drafted under a
`Refine` loop whose rubric judge scores the draft. Refunds are a
`SideEffect` the gate holds for `Ask`, the desk loads the
`refund_dispute_procedure` skill from a static-slot catalog, customer data
may not leave to email under the taint policy, redelivered tickets refund
once through journal fingerprints, confidence-escalation and approval
bookkeeping are exercised at the documented gates, and a long thread
compacts durably. Everything runs offline: a scripted model, fixture
tools, memory stores and a topic deliverer that replaces the broker. No
credential, no network, no daemon.

## Run it

```
go -C examples run ./support-triage
```

`Run` composes the pipeline over the scripted model, delivers one ticket
twice through the journal-keyed deliverer and prints the routed label,
the extracted entities, the reply subject, the spent scripted turns and
the replayed redelivery.

## Test it

```
go -C examples test -short -timeout 2m -run '^TestSupportTriageOffline$' ./support-triage/
```

Both commands run offline. The run needs no credential, no network and no
broker.

## Requirements → scenario ids

Every row cites the subtest that owns it. A renamed or removed upstream
subtest turns into a failing citation rather than a stale claim.

| Requirement | Scenario id | Owning subtest | Example reaches it |
|---|---|---|---|
| flow recipes — classify, route, extract and draft over one governed pipeline | `no id of its own` | `TestSupportTriageOffline/pipeline-classify-route-extract-draft` | `flow.Classify` over the three desk labels, `flow.Route` onto the label's route, `flow.Extract` for the entities and the drafted reply wrapped in `flow.Refine` with `flow.Judge` above the 0.7 threshold, composed with `flow.Pipeline`; `Invoke` returns the routed output and the scripted model spends exactly its four turns |
| skills — the refund-dispute procedure travels in the static-slot catalog | `no id of its own` | `TestSupportTriageOffline/refund-dispute-procedure` | `SkillHashes` pins `refund_dispute_procedure`, the provider's static-slot blocks name it in the assembled run's request, `load_skill` is `types.ReadOnly`, `refund_ticket` is `types.SideEffect` and its gate decision is `permission.Ask` |
| taint — customer data may not leave to email | `no id of its own` | `TestSupportTriageOffline/taint-customer-data-to-email` | the `stdtaint` hook with `ToExfil: types.TaintDeny` refuses the `send_email` call whose arguments carry the retrieved customer address, and the same call against a window without that block is allowed |
| stores — at-least-once delivery refunds once per journal fingerprint | `no id of its own` | `TestSupportTriageOffline/journal-fingerprint-idempotent-consumption` | the topic deliverer fingerprints the ticket payload with `std.CanonicalFingerprint`, executes the refund once, replays the recorded result on a redelivery and leaves exactly one completed entry under `ByFingerprint` |
| decider/permission — confidence escalation asks below the floor | `no id of its own` | `TestSupportTriageOffline/confidence-escalation` | `permission.DecideCall` with `permission.MinConfidence(0.9)`: a decider returning 0.4 asks, one returning 0.95 allows |
| limits — batch admission versus the interactive cap | `no id of its own` | `TestSupportTriageOffline/batch-admission-versus-interactive` | the stack carries `limit.Limits(types.BatchLimits, pricing)`; the same three-call scripted turn refuses under `types.RunLimits{MaxTurns: 4, MaxToolCalls: 2}` with `*types.LimitExceededError{Limit: "MaxToolCalls"}` (or `types.ErrBatchOverrun`) and admits under `MaxToolCalls: 20` |
| decider/permission — approval expiry and the pending cap | `no id of its own` | `TestSupportTriageOffline/approval-expiry-and-pending-cap` | `stdperm.NewExpiryQueue` resolves `RejectOnExpiry` to the `Reject` verdict and arms the waker at the request's deadline; `stdperm.NewPendingLimiter(2)` refuses the third ask with `Limit: "pending_approvals"` and admits again after `Release` |
| context — a long thread compacts durably | `no id of its own` | `TestSupportTriageOffline/compaction-on-long-thread` | the seeded backlog plus the first send's digest push the second send's reloaded history over the fixture window; the fold publishes a durable `types.Compaction` that `SessionLog.Load` returns |

## Public paths the example calls

| Path | Use |
|---|---|
| `gohan.Build`, `gohan.Defaults` via `std.Defaults()` | the stack: memory stores, scripted model, estimator, compaction guard and fallback, batch limits middleware |
| `gohan.NativeSpec` (`Request`, `Profile`, `ContextPolicy`, `Assemble`, `Tools`, `ToolChain`, `TaintPolicy`, `Decider`) | the single `support_triage` native definition |
| `gohan.NewNativeConversation` with `WithConversationRuns`, `WithConversationEventLog` | the governed conversation behind the run and compaction subtests |
| `conv.Send` | the sends of the skills, batch and compaction runs; the compaction thread's second send reloads the persisted history and its assembly publishes the fold |
| `stores.SessionLog.Append` / `Load` | the fixture-backlog append before the thread starts and the persisted history read back at the end |
| `stores.ContextPolicy` with `stdcontext.NewClearToolResults` and `stdcontext.NewSummarize` | the per-flow projection and compactor; `stdcontext.NewTruncate` and `stdguard.NewContextGuard()` sit beside it as fallback and guard |
| `flow.Classify`, `flow.Extract`, `flow.Route`, `flow.Refine`, `flow.Judge`, `flow.Pipeline` | the triage pipeline over the `scripted` profile |
| `skills.New` with `WithTrust(types.Trusted)`, `skills.Wire` | the catalog registration; the provider's blocks land in `Assemble`, its `load_skill` and `read_skill_resource` tools in `NativeSpec.Tools` |
| `stdtaint.New` + `permission.WithTaintHook` | the taint policy on the flow and the direct gate assertions bound with `types.WithTaintWindow` |
| `permission.DecideCall`, `permission.Gate` options (`MinConfidence`, `WithTaintHook`) | the offline gate assertions for refund `Ask` and confidence escalation |
| `limit.Limits` with `types.BatchLimits` and `gohan.WithLimits` | the batch admission preset and the narrow/wide `MaxToolCalls` caps |
| `std.Journal` with `std.CanonicalFingerprint` and `stores.NewMemoryJournal` (`Reserve`, `Complete`, `ByFingerprint`) | the governed delivery chain's journaled refund and the offline topic deliverer's once-per-ticket replay |
| `stdperm.NewExpiryQueue`, `stdperm.NewPendingLimiter` | the approval expiry verdict and the pending-ask cap |
| `gohantest.NewFakeTool` | the fixture tool bodies |
| `std.ExplainHandler` | the `explain` subcommand |

## Fixtures

| Fixture | Content |
|---|---|
| `pipelineModel` | four turns: classify `refund`, extract `{"order_id":"A-1001","amount_cents":4990}`, draft the reply, judge `{"score":0.9}` — all as `gohan_respond` tool arguments |
| `skillsRunModel` | one text turn; the subtest reads the assembled request, not the answer |
| `batchModel` | one turn issuing three `lookup_ticket` calls, then the closing text turn |
| `compactionModel` | a first send closing with a digest large enough that the reloaded second send crosses the 2000-token fixture window |
| `mapSkills` catalog | one `refund_dispute_procedure` skill declaring `refund_ticket` as its required tool, with one `escalation-matrix.md` resource |
| fixture tools | `lookup_ticket` (`ReadOnly`), `refund_ticket` (`SideEffect`, `RiskMedium`), `send_email` (`SideEffect`, `Capabilities.Exfil`) |
| `customerLookupResult` | the retrieved customer block whose tool origin anchors it in the taint window |
| `topicDeliverer` | the offline deliverer: fingerprint lookup, one effect under the journaled chain, replay of the recorded result on redelivery |
| `triagePrincipal` | tenant `local`, subject `triage-agent`, session read/write scopes, no approve scope |
| stores | `NewMemorySessionLog`, `NewMemoryRuns`, `NewMemoryEventLog`, `NewMemoryAuditLog`, `NewMemoryJournal` |

## `explain`

```
go -C examples run ./support-triage explain
```

Prints the JSON `std.ExplainHandler` serves for the `support_triage` flow
from `Stack.Explain`, with no provider call and no run budget spent. On a
non-TTY stdout the body is written as-is; a terminal gets it indented.

## Blocked legs

These legs stay unproven here; each row names what unblocks it.

| Blocked leg | State | Unblock condition |
|---|---|---|
| Jev decider live transport | unproven: no official Jev API exists, so the classify leg runs on the scripted profile only | official Jev API documentation and endpoint supplied, and `adapter/jev` wired into the example |
| Provider-live leg | unproven: no model-provider credential exists in the repository or CI | a credential source the run environment supplies to the provider profile |
| Kafka broker leg | replaced: the offline `topicDeliverer` stands in for the topic, so no broker is contacted | a reachable Kafka broker, its version pinned in the first admitted run's evidence |
