# invoice-extraction

An offline invoice pipeline: a nightly delivery brings a scanned invoice
as a `File` block, `flow.Extract[Invoice]` decodes it under the derived
strict schema, and the governed batch flow books the invoice in a mock ERP
through the journal-backed booking tool. The booking reserves its call
key, writes the ERP once and completes the journal entry, so a redelivery
of the same key replays the recorded result. The suspended-batch
composition suspends the submission with `types.AwaitingBatch`, persists
its checkpoint, and completes on `Resume` with the delivered batch result.

Nothing reaches a network, a filesystem, a credential, a daemon or a
container: every model turn, every tool result, the ERP and every store
are in-process fixtures. The example composes `gohan.Build`, the
`flow.Extract` recipe and one `gohan.NewNativeConversation` and drives the
real public path. The `flow.Pipeline` recipe stays unused: the booking leg
is the governed native conversation, and no shipped `std/flow` stage
consumes the extracted `Invoice`, so a composed second stage would add no
behavior.

## Run it

```
go -C examples run ./invoice-extraction
```

## Test it

```
go -C examples test -json -short -timeout 2m ./invoice-extraction/... -run '^TestInvoiceExtractionOffline$'
```

Both commands run offline: no credential, no network, no daemon.

## Requirements → scenario ids

Every row cites the subtest that owns it. A renamed or removed subtest
turns into a failing citation rather than a stale claim. These rows
register no id of their own; the ids behind them stay owned by their
upstream tests.

| Requirement | Scenario id | Owning subtest | Example reaches it |
|---|---|---|---|
| Block model and fidelity (`openspec/specs/messages/spec.md`, "Block model and fidelity") | `no id of its own` | `TestInvoiceExtractionOffline/fidelity-matrix-allowdrop` | a flow declaring `File` against a profile that declares it `Dropped` fails `gohan.Build` with `ErrFidelityDropped` naming the kind, the same flow builds once it lists `File` in `AllowDrop`, and a profile declaring `File` `Preserved` builds without it. It does not assert runtime block ordering or adapter-side drops. |
| Structured output (`openspec/specs/structured-output/spec.md`, "Structured output") | `no id of its own` | `TestInvoiceExtractionOffline/structured-output-modes` | constrained mode: the schema `std/structured.NewToolSchema(true)` derives rides the request with the `strict` marker, the scripted invoice decodes in one call and no tool is offered; validate/repair mode: a malformed first answer takes exactly one repair turn carrying the `gohan_respond` use and its retryable failure result, and a still-invalid answer after the `NewValidateRepair(1)` allowance ends in `types.ErrStructuredOutput` with the zero value refused. It does not assert bounds-only violations, refusal-as-JSON classification or truncation retries. |
| App-side fallback resolution (`openspec/specs/structured-output/spec.md`, "App-side fallback resolution") | `no id of its own` | `TestInvoiceExtractionOffline/structured-output-modes` | the capped-less profile receives `gohan_respond` with the derived schema instead of `ResponseSchema`, and its malformed tool-arguments answer repairs on the retry. It does not assert `ToolChoice` spelling or the permanent-failure class for unrepresentable schemas. |
| Exactly-once tool effects (`openspec/specs/stores/spec.md`, "Exactly-once tool effects") | `no id of its own` | `TestInvoiceExtractionOffline/journal-reserve-complete-replay` | the booking tool reserves the invoice's call key, completes the entry, and the redelivery replays the recorded result with the ERP write applied once, the fingerprint listing exactly one `Completed` entry. This proves the journal contract over `stores.NewMemoryJournal` only, not the same-transaction join (see the blocked table). |
| Suspension and resume (`openspec/specs/suspension/spec.md`, "Suspension and resume") | `no id of its own` | `TestInvoiceExtractionOffline/awaiting-batch-suspension` | the batch submission suspends with `types.AwaitingBatch` carrying a single-use token, the checkpoint persists with the run, session, flow and reason, `Resume` with a delivered batch result completes the run, writes the ERP exactly once, and the ERP read-back names the booked reference and the fixture invoice total, and the token is consumed afterwards. It does not assert cross-pod resume or token-mismatch refusals. |

## Blocked

| Leg | State | Unblock condition |
|---|---|---|
| same-transaction join (`stores.same-transaction-journal`) | not provable offline: `adapter/postgres` `Journal.CompleteTx` over a caller-owned `pgx.Tx` commits the tool's own write and the journal completion together, which needs a live Postgres and the `-tags full` build tag. The offline subtest proves the journal contract over `stores.NewMemoryJournal`, not the transactional join. | a reachable Postgres for the example's full-tag leg |
| provider-live leg of this example | blocked: no provider credential exists in the repository or in CI, so the scripted fixtures never run against a real provider here. | provider credentials supplied to the repository secret store and bound in the scheduled live workflow |

## Public paths the example calls

| Path | Use |
|---|---|
| `gohan.Build` with `std.Defaults()`, `WithModels`, `WithEstimator`, `WithModelMiddleware`, `WithNativeAgent` | the batch stack: the `invoice_extraction` native flow over the fixture tools, stores and decider; `FlowRequest.Blocks` declares the delivery's `File` block against the profile's fidelity entry |
| `gohan.FlowRequest` with `Blocks` and `AllowDrop` | the fidelity-matrix refusal and admission the first subtest asserts |
| `gohan.NewNativeConversation` with `WithConversationRuns`, `WithConversationEventLog`, `WithConversationCheckpoints` | the governed batch conversation; checkpoints wire in where the suspension needs them |
| `conv.Send`, `conv.Resume` | the batch deliveries, the `AwaitingBatch` suspension and the resume that completes it with `gohan.Deliver` carrying the batch result |
| `stores.NewMemoryCheckpoints`, `Peek` | the checkpoint read around the suspension and the consumed-token check after the resume |
| `stores.MemoryJournal` `Reserve`, `Complete`, `ByFingerprint` | the booking tool's idempotency contract and the replay assertion |
| `std.CanonicalFingerprint` | the booking fingerprint both deliveries share |
| `flow.Extract[Invoice]` with `flow.WithSchema`, `flow.WithRepairs` | the extraction recipe over the delivered `File` block, pinned by the `std/structured.NewToolSchema(true)` schema and bounded by `std/structured.NewValidateRepair(1)` |
| `std.ExplainHandler` contract | the `explain` subcommand, JSON on a non-TTY stdout |
| `stores.SessionLog.Append`/`Load` via the harness | every run message the assertions read back is persisted by the governed path, never by the example |

## Fixtures

| Fixture | Content |
|---|---|
| scripted model (`scriptedModel`) | fixed chunk turns, one per model call; `suspendAt` suspends one provider entry with `types.AwaitingBatch` before any answer; every request it receives is recorded |
| `answerModel` | text answers for the constrained mode, tool-argument answers for the schema-tool fallback |
| fixture delivery | the invoice PDF as a `types.File` block plus the booking instruction, sent over `batchSession` `invoice-batch-0042` |
| `bookingTool` (`book_invoice`) | `SideEffect` booking that reserves the journal key, writes the mock ERP once and completes the entry; a completed key replays the recorded result, a reserved key without an outcome reports `Unknown` and names the read-back |
| `erp_invoice` read-back | reads the mock ERP booking the run actually wrote |
| `fakeERP` | in-process map of invoice id to the booked reference and total plus the write count the exactly-once assertion reads |
| `Invoice` | the extracted document: id, bounded total, priced lines with bounded quantities |
| fixture principal | tenant `acme`, subject `ap-clerk`, session read/write scopes, no approve scope |
| stores | `NewMemorySessionLog`, `NewMemoryRuns`, `NewMemoryEventLog`, `NewMemoryAuditLog`, `NewMemoryJournal`, `NewMemoryCheckpoints` |

## `explain`

```
go -C examples run ./invoice-extraction explain
```

Prints the JSON `std.ExplainHandler` serves from `Stack.Explain` for the
`invoice_extraction` flow, with no provider call and no run budget spent.
Nothing beyond that surface is emitted.
