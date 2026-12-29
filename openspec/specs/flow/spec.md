# Flow and Conversation

Capability: `flow` · Spec v1.7 (ADR-0229) · Source of truth for this capability.

> **Contract tiers.** Code blocks in *Contract* are **normative** (ports, interfaces, error classes, stored shapes, event types, ordering rules) unless a block is marked `(illustrative)`, in which case names may change during M0 without a spec change. Prose rules in *Contract* are normative. Requirements are normative and each scenario ID is referenced by a test.

## Purpose

See `docs/overview.md` for how `flow` fits the architecture. Out of scope for this capability is anything owned by another capability spec; cross-references are by capability name.


## Contract

### 6.2 Flow and Conversation

```go
type AbortError struct {
	Reason string
}

var ErrNoPrincipal = errors.New("gohan: no principal in context")
var ErrEmptyHistory = errors.New("gohan: session has no messages")

type Flow[In, Out any] interface {
	Invoke(ctx context.Context, in In) (Out, error)
	Resume(ctx context.Context, t ResumeToken, r ResumeInput) (Out, error)
}

type Conversation interface {
	Send(ctx context.Context, sessionID string, msg Message) iter.Seq2[Event, error]
	Continue(ctx context.Context, sessionID string) iter.Seq2[Event, error]
	Resume(ctx context.Context, t ResumeToken, r ResumeInput) iter.Seq2[Event, error]
	Attach(ctx context.Context, runID string, afterSeq int64) iter.Seq2[Event, error]
	Cancel(ctx context.Context, sessionID string) error
	Steer(ctx context.Context, sessionID string, msg Message) error
	ActiveRun(ctx context.Context, sessionID string) (string, error)
}

type FlowOption func(*flowOptions)

func FlowFunc[In, Out any](name string, fn func(context.Context, In) (Out, error), opts ...FlowOption) Flow[In, Out]

type FeedbackTarget struct {
	SessionID string
	RunID     string
	MessageID string
}

type FeedbackSource int

const (
	Explicit FeedbackSource = iota
	Implicit
)

type Feedback struct {
	Target     FeedbackTarget
	Name       string
	Value      any
	Comment    string
	Correction []Block
	Source     FeedbackSource
	Version    int64
}

func (s *Stack) Feedback(ctx context.Context, sessionID string, f stores.Feedback) error

type HandoffContext struct {
	Reason string
	Skill  string
	Fields map[string]string
}

type HandoffError struct {
	Context HandoffContext
}

var ErrSessionHandedOff = errors.New("gohan: session is under human control")

type SessionControlReader interface {
	Control(ctx context.Context, sessionID string) (stores.SessionControl, error)
}

type SessionControlWriter interface {
	SetControl(ctx context.Context, sessionID string, control stores.SessionControl) error
}

type SessionController interface {
	TakeOver(ctx context.Context, sessionID string, token types.ResumeToken, operator types.Principal) error
	HandBack(ctx context.Context, sessionID string, operator types.Principal) error
	OperatorSend(ctx context.Context, sessionID string, operator types.Principal, msg Message) (Event, error)
}
```

`ActiveRun` is the owner-authorized discovery a client calls before `Cancel`:
it returns the id of the session's active run, where active means state
`Running` or `Resuming` with a live lease, and `ErrRunNotActive` when no such
run exists or its lease expired. It resolves a run another pod started through
the optional `SessionRunFinder` and discloses no run id to a principal that
fails the `Cancel` owner check. When the finder is present its liveness
decision is authoritative: a locally held candidate is accepted only when its
run id matches the finder's result. A store without the finder falls back to
the local run state and `RunActive`. It changes no `Send` semantics and
requires no idempotency key.

Neither graph constructor accepts a stack. A graph flow refuses `Invoke`
without a principal with `ErrNoPrincipal` before any node executes; a failure
in the constructor's nil-input guard is unchanged.

Implementations:

| Constructor | Backend |
|---|---|
| `gohan.FlowFunc` | plain Go / mock; `Resume` returns `ErrNotSuspendable` |
| `gohan.WithNativeAgent(gohan.NativeSpec)` | registers a native definition before `Build`, which resolves its profile, chains and tools once |
| `gohan.NewNativeConversation(stack, name, opts...)` | streaming chat on the resolved native definition |
| `gohan.NewForeignConversation(stack, name, opts...)` | streaming chat over a foreign-runtime definition (`einoflow`, `adkflow`) |
| `einoflow.FromRunnable[In, Out](r compose.Runnable[In, Out])` | eino `compose.Runnable[In, Out]` graph; `Invoke` requires a principal |
| `adkflow.FromWorkflow[In, Out](wf *workflow.Workflow)` | adk-go `workflow.Workflow` graph; `Invoke` requires a principal |
| `flow.Extract[Out](stack, profile string, opts...) Flow[[]Block, Out]` | single model call with `StructuredOutput`; no tools (M0) |
| `flow.Classify[L ~string](stack, profile string, labels []L, opts...) Flow[[]Block, L]` | constrained single-label choice (M0) |
| `flow.Quarantine[Out](stack, profile string, opts...) Flow[[]Block, types.Quarantined[Out]]` | untrusted-content extraction that carries the origins of the blocks it read (M1) |
| `flow.Route[In, Out](stack, decider, routes map[string]Flow[In, Out]) Flow[In, Out]` | decider-selected sub-flow (M1) |
| `flow.Pipeline[A, B, C](f Flow[A, B], g Flow[B, C]) Flow[A, C]` | sequential composition (M1) |
| `flow.MapReduce[In, Mid, Out](child, reduce, opts...)` | fan-out with `OnError` and `MaxParallelChildren` (M3) |
| `flow.Fork[In, Out](child, opts...)` | fan-out over inputs with ordered results (M3) |
| `flow.RAG[In, Out](stack, retriever types.Tool, answer Flow[[]Block, Out])` | governed retrieval as a `ContextProvider` around a flow (M4) |
| `flow.Judge[In](stack, profile string, rubric string) Decider[In, float64]` | LLM judge as a decider (M4) |

Streams returned by `Send`, `Resume` and `Attach` follow the error-tuple protocol in `streams`; non-streaming callers use `gohan.Last`/`gohan.Collect`.

**Takeover.** A session's `SessionMeta.Control` is `ControlAgent`, `ControlHandoffRequested` or `ControlHuman`. `SessionController` is the operator control surface; a transport discovers it by type assertion on `Conversation`. `TakeOver`, `HandBack` and `OperatorSend` require a principal of the owner's tenant with `session:control`. Each appends its audit record (`handoff_accepted`, `handoff_completed`, `operator_message`) with the principal before its first effect; an append failure returns with nothing changed. The record goes to the decision audit bound in `ctx`, else to the stack's `AuditLog`; with neither there is no record. `SetControl` admits by target value: `ControlHandoffRequested` admits the owner or `session:write`; every other value admits only the owner or `session:control`. `SessionControlReader.Control` reports `ControlAgent` for a session without a row and takes no row lock.

`TakeOver` refuses before any effect, in this order: an empty subject (`ErrNoPrincipal`); a session log without both `SessionControlWriter` and `SessionControlReader`; a non-empty `token` without an expiry binding in `ctx`; an operator of another tenant or without `session:control` (`ErrSessionForbidden`). Its effects then run in this order: the `handoff_accepted` record, `ControlHuman`, a cancel signal to the live run (it stops at its next safe point), the token's expiry (`not_executed: handed_off`), and a wait for the run's lease. A failure after `ControlHuman` is set leaves every earlier effect standing and returns its error; a repeated `TakeOver` re-applies the remaining effects. The wait returns a lease inspection error with every effect standing, and ends without an error when the lease drops, the caller's context ends or `LeaseTTL` elapses.

The driver's handoff request records `handoff_requested` with the principal when an audit sink is available.

While `ControlHuman`, `Send` appends the user message, emits `Done{Reason: StopHandedOff}` at once, runs nothing and costs nothing. `Continue` and `Resume` fail with `ErrSessionHandedOff`. `Resume` reads control after ownership and before run admission or token consumption, leaving the token pending. Notes and shared state are untouched. `OperatorSend` appends an assistant message with `OriginOperator{Subject}` and streams `AssistantMessage{Operator: true}`. A flow or tool requests a human by returning `*types.HandoffError` (via `request_human`): the run ends handed off and control becomes `ControlHandoffRequested`. `HandBack` sets `ControlAgent`. Operator turns enter later history through `PromptSet.OperatorTurn`. `evals.Import` excludes them unless `evals.IncludeOperator()` is set.

**Titles.** `std/flow.Title` is an `Extract[string]` recipe (at most six words, no tools) run by the harness after the first `Done` of a session's first primary run, as its own governed run of `Kind: SessionChild` with cost tag `title`, on the profile from `agent.WithTitleProfile` (default: the cheapest profile in the stack); the result is written with `UpdateSession`. A session whose `TitleLocked` is set is never retitled; a fork inherits the parent's title with the suffix `(edited)` and is not titled again. Until a title exists the index holds an empty `Title`.

**Feedback.** `Stack.Feedback` records a user or application signal about a run or one assistant message: `Value` is `bool`, `float64` or `string` (categorical); `Name` matches the tool-name grammar. It admits the caller like `Inspect`, fills an empty `Target.SessionID` from `sessionID`, and refuses an empty `sessionID`, a different `Target.SessionID` or a run of another session. It is idempotent on `(Target, Name, Subject)` — a later call overwrites and bumps `Version` — and stored through the `FeedbackStore` port (`stores`). `Comment` and `Correction` carry `OriginUser` and are never assembled into a request, written to notes or subject memory, or shown to the model; they exist for evals and operators. Each call appends an audit record `feedback` when a decision audit is configured in `ctx` (no sink, no record), emits `FeedbackRecorded` on the run's `EventLog` when one exists, and increments `gohan.feedback{name, flow, release, variant}` (`telemetry`).

`Continue` runs one assistant turn on the existing history without appending input; it is owner-checked and follows the same lifecycle, lease, limits and idempotency rules as `Send`, and fails with `ErrEmptyHistory` on a session without messages. Regenerate is `Stores.ForkSession(s, lastUserMessage)` then `Continue`; editing a message is `ForkSession(s, messageBefore)` then `Send(edited)`.

Concurrency and idempotency at the seam:

- `Send`/`Invoke` on a session with a live lease returns `ErrRunActive`; core never queues. `Cancel(ctx, sessionID)` is owner-checked, posts `SignalCancel` to the run's mailbox (`stores`), which the lease holder observes at its next safe point (the `SideEffect` cancel shield is unchanged), and signals once. It waits for a primary run only when the runs store exposes a lease reader; lease release, `LeaseTTL` or caller cancellation ends the wait. A lease inspection error, including a cancellation error returned by the reader, propagates from the wait without a second signal and without a fallback to the bool-only path. Shadow cancellation retains its no-wait behavior, and a store with no lease reader does not poll after the signal.
- **Steering.** `Steer(ctx, sessionID, msg)` is owner-checked, runs `msg` through the `StageInput` guard exactly as `Send` does, and posts `SignalSteer{msg}` to the live run's mailbox; it returns `ErrRunNotActive` when the session has no `Running` run (the client then calls `Send`) and `ErrMailboxFull` past `MaxPendingSignals`. A suspended run (`HumanApproval`, `AwaitingInput`, …) is not `Running`. The runtime appends drained steers to history at the next safe point (`runtime`); a steer is never lost: steers arriving after the model's final reply make the run take one more turn while `MaxTurns` has turns left, otherwise the run ends with `Done(StopLimit)` (`limits`). A transport's three modes are therefore: *steer* → `Steer`; *interrupt* → `Cancel` then `Send`; *queue* → wait for `Done`, then `Send` — the queue lives in the client, never in core.
- With `IdempotencyKey(ctx)` set, `Send`/`Invoke` dedup through `Runs.ByOperation(key)`: an existing run is reattached (`Conversation`, via `EventLog` from `Seq` 1) or its stored result returned (`Flow`, via `ResultRef`), and no message is appended; without a key there is no dedup.

Typed output on `Conversation`: when the underlying agent flow has `Out ≠ string`, the final `AssistantMessage` carries the value as one `Text` block of canonical JSON and `Done.Result` carries the same bytes as `json.RawMessage`; clients never parse assistant prose for structured results.

Agent flows map `In` to the user message via `Render func(In) []Block` (default: JSON of `In`, or the string itself) and produce `Out` via the `StructuredOutput` strategy (`Out = string` → final text).


## Requirements

### Requirement: Idempotency replay authorizes target session

`Send` and `Continue` idempotency replays (`OperationExistsError`) MUST verify that the recorded run belongs to the target session and authorize the caller before attaching.

#### Scenario: Idempotency replay authorizes session ownership
ID: `flow.idempotency-replay-authorized`
- **WHEN** a same-tenant caller without access to the original session submits a duplicate operation ID on `Send` or `Continue`
- **THEN** replay fails with `ErrSessionForbidden` and emits no events

### Requirement: Duplicate added tool names are rejected

`NewNativeConversationWithTools` MUST reject duplicate tool names across both the base set and added tools.

#### Scenario: Duplicate added tool names are rejected
ID: `flow.duplicate-tool-rejected`
- **WHEN** `NewNativeConversationWithTools` receives two added tools with the same name
- **THEN** construction returns an error instead of binding mismatched specs and implementations

### Requirement: Chained resume keeps verified approver

Chained resume MUST preserve the verified decision approver independently of the originator principal.

#### Scenario: Chained resume keeps verified approver
ID: `flow.chained-resume-keeps-approver`
- **WHEN** a separate approver resumes a parent run suspended on a child flow's approval
- **THEN** the child receives the verified approver identity for eligibility and audit while execution runs under the originator's credentials

### Requirement: Control fencing against takeover

Primary lease admission and automatic preempted recovery MUST refuse to start under `ControlHuman`. When the session log supports takeover, model-initiated handoff MUST transition only from `ControlAgent`. Repeating a handoff request MUST leave `ControlHandoffRequested` unchanged. The lease admission fence applies within a Stack.

#### Scenario: Takeover fences competing admission
ID: `flow.takeover-fences-admission`
- **WHEN** `TakeOver` transitions a session to `ControlHuman` concurrently with `Send` or `Resume`
- **THEN** an admission ordered after the human transition starts no work and acquires no lease. Takeover cancels any run admitted first

#### Scenario: Handoff write is conditional on agent control
ID: `flow.handoff-conditional-control`
- **WHEN** a model-requested handoff commits after `TakeOver` has already set `ControlHuman`
- **THEN** `ControlHuman` is preserved and not overwritten

#### Scenario: Preempted recovery respects human control
ID: `flow.preempted-respects-human-control`
- **WHEN** `Stack.Recover` encounters a `Preempted` checkpoint on a session under `ControlHuman`
- **THEN** recovery leaves the token unconsumed and starts no run

### Requirement: Flow contract

The governed single-call recipes MUST be `Extract`, `Classify` and
`Quarantine`. The composition recipes `Route`, `Pipeline`, `MapReduce`,
`Fork`, `RAG`, `Judge` and `Refine` MUST compose them and the agent flow.
`Quarantine[Out]` MUST be `Extract` restricted to untrusted content, offering
no tool, and MUST return `Quarantined[Out]`: the decoded value with the
origins of the blocks it was extracted from. The recording path MUST attach
those origins to the recorded result blocks.

#### Scenario: quarantine retains origins
ID: `flow.quarantine-origins`
- WHEN quarantine extracts a value from untrusted blocks with distinct origins
- THEN the returned value and recorded result blocks retain the input origins

#### Scenario: plain invoke
ID: `flow.plain-invoke`
- WHEN a `FlowFunc` returns `x`
- THEN `Invoke` returns `x, nil` and emits a `gohan.flow` span

#### Scenario: cancel from another request
ID: `flow.cancel-other-request`
- WHEN a second HTTP request calls `Cancel(sessionID)` while a `Send` streams on another pod
- THEN the run stops at its next safe point, `Done{Reason: cancelled}` is emitted, and `Cancel` returns after `Runs` shows the run finished

#### Scenario: steer applied at boundary
ID: `flow.steer-applied-at-boundary`
- WHEN `Steer(sessionID, "use the cheaper carrier")` is called while a tool batch executes
- THEN the batch completes, the steer is appended after the tool results as an `OriginUser` message, `SteerApplied{MessageID}` is emitted, and the next model call sees it

#### Scenario: steer preserves adjacency
ID: `flow.steer-preserves-adjacency`
- WHEN a steer is applied after a two-call batch
- THEN the assistant message with two `ToolUse` is followed by their two `ToolResult`s and only then by the steer

#### Scenario: steer after final reply runs a turn
ID: `flow.steer-after-final-reply-runs-turn`
- WHEN a steer is posted after the model produced a reply with no tool calls and before `Finish`
- THEN `Finish` returns `ErrSignalsPending`, the steer is appended and one more model turn runs, counted against `MaxTurns`

#### Scenario: steer with no active run
ID: `flow.steer-no-active-run`
- WHEN `Steer` is called on a session whose run is finished or suspended
- THEN `ErrRunNotActive` is returned, nothing is appended, and the client falls back to `Send`

#### Scenario: send during active run
ID: `flow.send-during-active-run`
- WHEN `Send` is called on a session whose lease is live
- THEN `ErrRunActive` is returned before any message is appended

#### Scenario: idempotent send
ID: `flow.idempotent-send`
- WHEN `Send` is retried with the same `IdempotencyKey(ctx)` after the first call succeeded
- THEN no second user message is appended, no second run starts, and the caller receives the original run's events from `Seq` 1

#### Scenario: extract recipe
ID: `flow.extract-recipe`
- WHEN `flow.Extract[Invoice]` runs over a document block with a scripted model returning valid JSON
- THEN `Invoke` returns the typed `Invoice`, the request carried the derived schema, and no tool was offered

#### Scenario: classify recipe
ID: `flow.classify-recipe`
- WHEN `flow.Classify` runs with labels `[refund, billing, other]` and the model returns `billing`
- THEN `Invoke` returns the typed label; a value outside the label set is a `ValidateRepair` retry then a `Permanent` error

#### Scenario: typed result on conversation
ID: `flow.typed-result-on-conversation`
- WHEN a `Conversation` wraps an agent flow with `Out = Itinerary`
- THEN the last `AssistantMessage` is one `Text` block of JSON and `Done.Result` unmarshals into `Itinerary`

#### Scenario: takeover pauses the agent
ID: `flow.takeover-pauses-agent`
- WHEN an operator calls `TakeOver` while a run is streaming with a pending `HumanApproval` token
- THEN the run stops at its next safe point, the token is expired with `not_executed: handed_off`, `Control` is `ControlHuman` and audit holds `handoff_accepted` with the operator

#### Scenario: resume under human control refused
ID: `flow.resume-under-human-control-refused`
- WHEN an authorized approver resumes a pending token under `ControlHuman`
- THEN `Resume` fails with `ErrSessionHandedOff`, the token stays pending and no lease is taken

#### Scenario: takeover refused before effect
ID: `flow.takeover-refused-before-effect`
- WHEN takeover has a token without an expiry binding, or its audit append or control write fails
- THEN it returns the error without signalling the run, consuming the token or changing control

#### Scenario: handoff request needs session write
ID: `flow.handoff-request-needs-session-write`
- WHEN a same-tenant principal with `session:write` and without `session:control` starts a run that requests a human
- THEN control becomes `ControlHandoffRequested` and that principal cannot write `ControlHuman` or `ControlAgent`

#### Scenario: operator message carries origin
ID: `flow.operator-send-origin`
- WHEN the operator calls `OperatorSend`
- THEN the message is appended with `RoleAssistant` and `OriginOperator{Subject}`, attached clients receive `AssistantMessage{Operator: true}`, and no model call occurs

#### Scenario: send during human control runs nothing
ID: `flow.send-during-human-control-no-run`
- WHEN the user sends a message to a `ControlHuman` session
- THEN it is appended, `Done{Reason: StopHandedOff}` is emitted, `Runs` records no run and `Continue` returns `ErrSessionHandedOff`

#### Scenario: feedback owner-checked
ID: `flow.feedback-owner-checked`
- WHEN a principal from another tenant calls `Stack.Feedback` for a session
- THEN `ErrSessionForbidden` is returned before any store write

#### Scenario: feedback idempotent per name
ID: `flow.feedback-idempotent-per-name`
- WHEN the same subject rates message `m3` `thumbs: false` then `thumbs: true`
- THEN one feedback row exists for `(m3, thumbs, subject)` with `Version` 2 and value `true`

#### Scenario: feedback never in context
ID: `flow.feedback-never-in-context`
- WHEN feedback with a `Comment` and a `Correction` is recorded and the session continues
- THEN no later request, note or memory entry contains the comment or correction

#### Scenario: continue without input
ID: `flow.continue-without-input`
- WHEN `Continue` is called on a session whose last message is from the user
- THEN one assistant turn runs, no user message is appended and `Done` is emitted

#### Scenario: regenerate is fork and continue
ID: `flow.regenerate-is-fork-and-continue`
- WHEN a client forks a session at its last user message and calls `Continue` on the fork
- THEN the fork gets a new assistant message, the parent's history is unchanged, and the fork's first model call reports cached input tokens for the shared prefix

#### Scenario: not suspendable
ID: `flow.not-suspendable`
- WHEN `Resume` is called on a `FlowFunc`
- THEN it returns `ErrNotSuspendable`

#### Scenario: backend swap
ID: `flow.backend-swap`
- WHEN the S1 acceptance test suite runs against the S1 native flow and the S4 eino graph flow with the same scripted model
- THEN both pass without changes to test code

### Requirement: Active run trusts the store clock

`ActiveRun` SHALL accept the store's liveness decision when `RunForSession` is available. A locally held candidate SHALL be accepted only when its run id matches the returned run. A store without the finder SHALL keep the `ByID` and `RunActive` fallback.

#### Scenario: Store reports a live run
ID: `flow.active-run-trusts-store-clock`
- WHEN `RunForSession` reports a live run
- THEN `ActiveRun` returns its id without a second liveness check

### Requirement: Graph flow constructors

`einoflow.FromRunnable[In, Out]` SHALL accept a `compose.Runnable[In, Out]` and return `gohan.Flow[In, Out]`. `adkflow.FromWorkflow[In, Out]` SHALL accept a `*workflow.Workflow` and return `gohan.Flow[In, Out]`. Neither constructor accepts a stack. Graph invocation SHALL require a principal before any node executes.

#### Scenario: Runnable graph principal admission
ID: `flow.eino-graph-principal-admission`
- WHEN a caller with a principal constructs and invokes a real runnable graph
- THEN the graph executes and returns its result
- AND invocation without a principal fails before any node executes

#### Scenario: Workflow graph principal admission
ID: `flow.adk-graph-principal-admission`
- WHEN a caller with a principal constructs and invokes a real workflow graph
- THEN the graph executes and returns its result
- AND invocation without a principal fails before any node executes

### Requirement: Cancellation reports failed lease inspection

`Cancel` SHALL signal a live run once. It SHALL wait for a primary run only if the runs store exposes a lease reader. Lease release, the deadline or caller cancellation ends the wait. A lease inspection error, including a cancellation error returned by the reader, SHALL propagate without a second signal or a fallback. Shadow cancellation SHALL retain its no-wait behavior.

#### Scenario: Cancellation wait ends when caller cancels
ID: `flow.cancel-wait-ends-on-context`
- WHEN a caller cancels its context during a live primary run's lease wait
- THEN `Cancel` stops waiting without reporting an inspection error
- AND a cancellation error returned by lease inspection is propagated instead

### Requirement: Route selects a subflow

`Route[In, Out](s *gohan.Stack, d types.Decider[In, string], routes map[string]gohan.Flow[In, Out]) gohan.Flow[In, Out]` MUST select the route whose key equals the decider value. An unknown key MUST fail `Failed(Permanent)` and name the key. Confidence MUST reach the `gohan.decide` span.

#### Scenario: route selects subflow
ID: `flow.route-selects-subflow`
- WHEN the decider returns a route key that is present in the routes map
- THEN that route's flow runs and its confidence reaches the `gohan.decide` span
- WHEN the decider returns a key absent from the routes map
- THEN the call fails `Failed(Permanent)` and the error names the key

### Requirement: Sequential composition

`Pipeline[A, B, C](f gohan.Flow[A, B], g gohan.Flow[B, C]) gohan.Flow[A, C]` MUST invoke the first flow, then the second with the first flow's output. A first-flow error MUST prevent the second invocation.

#### Scenario: pipeline composes sequentially
ID: `flow.pipeline-sequential-composition`
- WHEN the first flow succeeds with output `b`
- THEN the second flow is invoked with `b` and its output is returned
- WHEN the first flow fails
- THEN the second flow is not invoked and the first flow's error is returned

### Requirement: Retrieval wrapping

`RAG[In, Out](s *gohan.Stack, retriever types.Tool, answer gohan.Flow[[]types.Block, Out]) gohan.Flow[In, Out]` MUST invoke the retriever as a governed `ReadOnly` tool. Retrieved blocks MUST pass `StageToolResult` and enter assembly as a `ContextProvider`. The answer flow's input mapping MUST render `In`.

#### Scenario: retrieval is guarded
ID: `flow.rag-retrieval-guarded`
- WHEN the retriever returns blocks
- THEN it runs as a governed `ReadOnly` tool and its blocks pass `StageToolResult` before entering assembly
- AND the answer flow receives them as a `ContextProvider` with `In` rendered through its input mapping

### Requirement: Judge as decider

`Judge[In](s *gohan.Stack, profile string, rubric string) types.Decider[In, float64]` MUST make one `Extract`-style call returning a score in `[0,1]`. It MUST NOT import `std/evals`. Rules-decider confidence semantics MUST remain unchanged.

#### Scenario: judge returns a score
ID: `flow.judge-decider-score`
- WHEN the judge evaluates input through the named profile and rubric
- THEN one `Extract`-style call returns a score in `[0,1]`
- AND a rules decider still returns confidence `1`

### Requirement: Bounded refinement

`Refine[Out](s *gohan.Stack, generate gohan.Flow[[]types.Block, Out], judge types.Decider[Out, float64], threshold float64, maxIterations int) gohan.Flow[[]types.Block, Out]` MUST enforce the iteration cap. It MUST refuse a zero or negative cap at construction.

#### Scenario: refinement has an iteration cap
ID: `flow.refine-iteration-cap`
- WHEN refinement reaches its iteration cap
- THEN it stops and makes no further iteration
- WHEN it is constructed with a zero or negative cap
- THEN construction fails before any generation

### Requirement: Title generation

The title generator MUST be `std/flow.Title`, an `Extract[string]` recipe of at
most six words that offers no tool. The harness MUST start it after the first
`Done` of a session's first primary run as its own governed run of
`Kind: SessionChild` with cost tag `title`, on the profile from
`agent.WithTitleProfile` (default: the cheapest configured profile), and MUST
write the result with `UpdateSession`. The primary run's `Done` MUST NOT be
delayed by the title run.

#### Scenario: title generated after first done
ID: `flow.title-generated-after-first-done`
- WHEN a new session's first run completes
- THEN one child run with cost tag `title` produces a title of at most six words and the index shows it; the primary run's `Done` was not delayed by it

### Requirement: Title lock and inheritance

Generation MUST skip sessions with a title or `TitleLocked` set. It MUST serialize competing generation attempts and release each claim on success, refusal or failure. A generated write MUST set and lock the title only if it is still empty and unlocked, so a concurrent rename wins. Each session is titled at most once. A fork inherits the parent's title with the suffix `(edited)` and is not titled again. Until a title exists the index holds an empty `Title`.

#### Scenario: title locked by rename
ID: `flow.title-locked-by-rename`
- WHEN the owner renames a session and later runs complete
- THEN no title run is started and the user's title stays
- WHEN a rename commits while a title run for the session is generating
- THEN the conditional generated write refuses and the user's title stays

#### Scenario: title claim released
ID: `flow.title-claim-released`
- WHEN the title generation run for a session completes or fails
- THEN the session's claim entry is released and a conversation serving many sessions retains no per-session claim state
- WHEN the generated write is refused or fails
- THEN the claim is still released and a later run of the same session may attempt the title again

### Requirement: Conversation run tracking

A conversation MUST NOT retain per-run or per-session tracking entries beyond their use. Once no attacher can wait on a run, a late attach resolves its terminal outcome from durable state. A failed input append MUST clear the session's live entry before returning the error. Admission still follows the durable run lease.

#### Scenario: run-end marker released
ID: `flow.run-end-marker-released`
- WHEN a run's last event is delivered and every attacher has stopped
- THEN the run's end marker is dropped and a later attach replays the terminal state from the store
- WHEN a late attach arrives with a cursor before, at or past the terminal event after the marker is dropped
- THEN the attach resolves the terminal outcome from durable state and returns instead of waiting

#### Scenario: failed input append untracks
ID: `flow.send-input-failure-untracks`
- WHEN the input append of a `Send` fails after the run started and the failed run finalizes
- THEN the session's live entry is cleared and a later `Send` starts a fresh run instead of returning `ErrRunActive`
- WHEN the append and the terminal finalization both fail
- THEN the live entry is still cleared and the next `Send` returns `ErrRunActive` until the durable lease expires or `Recover` reclaims it

### Requirement: Human handoff terminal outcome

A model request for a human MUST be a terminal outcome, not a suspension. The
`request_human` built-in tool MUST return a `types.HandoffError` carrying the
`HandoffContext`; the error MUST join the control-error class that never renders
as a `ToolResult`, and the lifecycle MUST close the run with
`Done{Reason: StopHandedOff}` — never `Suspended` — with no `ResumeToken`, so
`Resume` cannot continue it.

#### Scenario: request human ends the run
ID: `flow.request-human-ends-run`
- WHEN the model calls `request_human` with a reason
- THEN the run ends `Done{Reason: StopHandedOff}`, `Control` is `ControlHandoffRequested` with the `HandoffContext`, and no resume token exists

### Requirement: Human handoff control transition

The same terminal transition MUST write
`ControlHandoffRequested`, persist the `HandoffContext` on the session index,
and audit the transition as `handoff_requested`.

#### Scenario: control transition happens once
ID: `flow.handoff-control-transition-once`
- WHEN `request_human` ends a run and the session index with a control writer is present
- THEN the `HandoffContext` is persisted, `Control` is `ControlHandoffRequested`, `handoff_requested` is audited once, and the handoff callback fires once

### Requirement: Operator turn fencing

After `HandBack` restores `ControlAgent`, assembly MUST fence the operator
turns: every history block whose origin is `OriginOperator` MUST be projected
with a preceding `PromptSet.OperatorTurn` marker so the operator turns are
wrapped as one marked segment, and the model's reply MUST carry `OriginModel`.
History MUST NOT be rewritten by the projection.

#### Scenario: hand-back fences operator turns
ID: `flow.handback-fences-operator-turns`
- WHEN `HandBack` is called after two operator messages and the user sends again
- THEN the assembled request contains both operator turns wrapped by `PromptSet.OperatorTurn` and the model's reply is `OriginModel`


### Requirement: Handoff terminal transition

A model-requested human handoff MUST perform its control transition exactly
once. The lifecycle MUST NOT carry two competing handoff branches that each
close the run. With a session index, the transition MUST persist the
`HandoffContext`, set `ControlHandoffRequested` and audit `handoff_requested`.
When an optional store is absent, the transition MUST skip only that step and
MUST still close the run with `Done{Reason: StopHandedOff}`. An optional
handoff callback MUST fire exactly once.

#### Scenario: optional-store configuration still closes the run
ID: `flow.handoff-optional-store`
- WHEN the session index or the control writer is absent
- THEN only the missing step is skipped, the run still ends with `Done{Reason: StopHandedOff}`, and the handoff callback fires once

#### Scenario: handed-off state is preserved
ID: `flow.handoff-state-preserved`
- WHEN the handoff closes the run
- THEN the persisted `HandoffContext` and the returned state match the error's `HandoffContext`

#### Scenario: no resume token after handoff
ID: `flow.handoff-no-resume-token`
- WHEN a run ends from `request_human`
- THEN no `ResumeToken` is minted and `Resume` cannot continue the run

### Requirement: Native definition construction

A native flow MUST be registered as a `gohan.NativeSpec` through `gohan.WithNativeAgent` before `Build` resolves it, and `gohan.NewNativeConversation(stack, name, opts...)` MUST read that resolution without recomputing it. `Request.Tools` MUST derive from `NativeSpec.Tools` during resolution and MUST NOT be supplied independently. An unknown definition or profile name MUST fail before any provider call.

#### Scenario: definition resolved once
ID: `flow.native-definition-resolved-once`
- WHEN a stack registers one `NativeSpec` and `Build` resolves its profile, chains and tools
- THEN `NewNativeConversation` reads that resolution, and `Explain` projects the same configuration with zero provider calls and no run budget spent

#### Scenario: tools have one source
ID: `flow.native-tools-single-source`
- WHEN a `NativeSpec` declares `Tools` and its `Request` carries a different tool list
- THEN resolution derives `Request.Tools` from `NativeSpec.Tools`, and the resolved flow executes exactly the derived set

### Requirement: Feedback targets identify the authorized session

The flow Contract SHALL declare `func (s *Stack) Feedback(ctx context.Context, sessionID string, f stores.Feedback) error`. Audit requires a configured sink.

Before admission, `Feedback` SHALL fill an empty target session from `sessionID`. It SHALL reject an empty `sessionID`, a different target session, or a run from another session. Refusal or lookup failure SHALL precede storage, audit, events and telemetry.

#### Scenario: Feedback target session consistency
ID: `flow.feedback-target-session-consistent`
- WHEN an authorized caller submits feedback with an empty target session ID
- THEN the method argument supplies the target session ID before authorization and storage
- WHEN the target session ID contradicts the method argument or the target run belongs to another session
- THEN the call fails before feedback storage, audit, event publication or telemetry

### Requirement: Native constructors refuse foreign registrations

The native constructors SHALL refuse a name registered as foreign.

#### Scenario: Foreign name at native construction
ID: `flow.native-constructor-refuses-foreign`
- WHEN `NewNativeConversation` or `NewNativeConversationWithTools` receives a name registered foreign
- THEN it returns an error and no conversation

### Requirement: Governed recipe invocation

An invocation MUST apply the selected flow policy, its model chain then the stack middleware, around the primary attempt. Selection MUST be explicit and validated at construction: an unknown flow, a flow bound to another profile, or an invalid chain MUST fail before any provider call. Without a selection, construction stays profile-only. Configured system instructions and the output ceiling MUST apply to initial and repair requests without changing the schema strategy or tool choice.

#### Scenario: recipe policy path
ID: `flow.recipe-policy-path`
- **WHEN** a deprecated profile redirects a recipe to its successor
- **THEN** both attempts run the selected flow policy and the stack middleware once each, and each provider attempt enters admission exactly once with its own profile and credential identity
- **AND** the redirected request carries the same system instruction and output ceiling as the primary

#### Scenario: invalid policy selection
ID: `flow.recipe-policy-selection`
- **WHEN** a recipe is constructed with `WithFlow` naming an unknown flow or a flow bound to another profile
- **THEN** construction fails naming the flow before any provider call

#### Scenario: recipe request settings
ID: `flow.recipe-request-settings`
- **WHEN** a configured Extract or Classify invocation repairs an invalid result
- **THEN** both requests carry the system instruction and output ceiling and preserve the selected schema strategy

### Requirement: Recipe redirect across attempts

A deprecated attempt MUST redirect once to the declared successor, using the successor's own profile, credential and request settings. Before the successor provider call the request MUST be checked against the successor's capabilities, and an incompatible request MUST fail `ClassPermanent` before provider entry. A repair MUST restart at the selected profile. A successor that reports deprecation again MUST end the invocation after that attempt.

#### Scenario: redirect sequence across a repair
ID: `flow.recipe-redirect-sequence`
- **WHEN** the primary is deprecated on the initial attempt and on the repair attempt
- **THEN** the attempts run primary, successor, then primary again and its successor, each redirecting at most once, and the second deprecation ends the invocation with no third attempt

#### Scenario: successor cannot serve the request
ID: `flow.recipe-successor-compat`
- **WHEN** a redirect would send a request setting the successor profile cannot serve, such as a response schema without `Caps.Constrained`
- **THEN** the invocation fails `ClassPermanent` naming the setting before the successor provider call and never sends the request unchanged

### Requirement: Recipe settlement and accounting

A recipe call MUST run the stack's model chain around the primary attempt and the successor attempt. The recipe consumer MUST NOT charge the run ledger. A usage recorder carried by the invocation context MUST receive one record per ledger charge of that invocation and MUST NOT charge. Without a limit step in the chain nothing is charged or reported. An invocation without an inherited ledger MUST get a fresh one.

#### Scenario: recipe repair settles once
ID: `flow.recipe-settlement-once`
- **WHEN** a recipe repairs once inside a run capped by `MaxCost` and `MaxTotalTokens`
- **THEN** the limit step charges each attempt once, the consumer charges nothing, the recorder sees exactly one record per charge, and the run totals equal the reported usage

### Requirement: Recipe run limits

An invocation MUST inherit the run's ledger and resolved bounds when the context carries them. Without an inherited ledger it MUST get a fresh one seeded from the selected flow's resolved bounds. A selected policy MUST NOT replace an inherited bound, and a zero optional field MUST stay unbounded. Exact equality with a bound permits another attempt; only a total above it refuses. Exhausting an inherited limit means a hard overrun; a soft-ratio crossing warns and never refuses.

#### Scenario: recipe shared limits
ID: `flow.recipe-shared-limits`
- **WHEN** the first attempt's settlement makes the inherited cost tree exceed `MaxCost`
- **THEN** that attempt aborts with `*LimitExceededError{Limit: "MaxCost"}`, the repair is refused before provider entry through the same ledger, and the ledger records exactly that one attempt's spend

#### Scenario: standalone recipe gets a fresh ledger
ID: `flow.recipe-standalone-ledger`
- **WHEN** a recipe with a selected flow runs with no inherited ledger and settles past the flow's resolved `MaxTotalTokens`
- **THEN** exactly one fresh ledger is created at invocation entry and the abort names `MaxTotalTokens` with that ledger's total

### Requirement: Recipe usage recorder

A usage recorder MUST be carried by the invocation context and MUST receive one record per ledger charge of its invocation, without charging. A record MUST carry the serving profile, settled usage, pricing, cost and a reported flag. `Reported` MUST be false when the call ended without a usage chunk, so absent usage never reads as zero. Estimates count as reported, and a record MUST carry no credential identity.

#### Scenario: recipe usage scope
ID: `flow.recipe-usage-scope`
- **WHEN** two callers share a handle and one repairs its response
- **THEN** each context recorder sees only its own measured usage including repair attempts, and neither recorder charges the ledger

#### Scenario: recorder reports absence and estimates
ID: `flow.recipe-recorder-record`
- **WHEN** one attempt reports usage and another ends without a usage chunk
- **THEN** each charge yields one record, the first reports the settled usage and pricing, the second reports `Reported` false with zero usage, and neither carries a credential identity

### Requirement: Recipe attempt telemetry

Each provider attempt MUST emit one chat span, closed on success, error or cancellation, carrying its terminal outcome and any reported usage. A redirected invocation MUST emit one span per attempt. A span MUST NOT carry prompt content, credentials or other sensitive metadata.

#### Scenario: recipe span lifetime
ID: `flow.recipe-span-lifetime`
- **WHEN** a provider attempt succeeds, fails or is cancelled during consumption, and a redirect adds a second attempt
- **THEN** each attempt has exactly one chat span with its terminal outcome and reported usage, and no span carries prompt content or credentials

### Requirement: Recipe caller scope

`WithFlow` MUST apply to `Extract`, `Classify` and `Quarantine`. `Judge`, `Title` and declarative callers MUST keep profile-only construction. `Quarantine` MUST keep its no-tool rule and return the input origins it read.

#### Scenario: recipe scope
ID: `flow.recipe-scope`
- **WHEN** each governed recipe caller is constructed with and without `WithFlow`
- **THEN** Extract, Classify and Quarantine select the flow policy, Quarantine offers no tool and keeps its origins, and Judge, Title and declarative calls stay profile-only

### Requirement: Recipe construction compatibility

`Stack.RecipeModel` MUST keep its signature. The flow policy MUST arrive through `Stack.RecipeModelFor` and `std/flow.WithFlow`, and existing constructors with no new options MUST behave as before.

#### Scenario: profile-only construction unchanged
ID: `flow.recipe-profile-only`
- **WHEN** an existing recipe constructor is called with no new options
- **THEN** it composes the stack middleware and admission exactly as before, with no flow chain and no recorder requirement

### Requirement: Handoff error and FlowFunc signature parity

A tool requesting human handoff MUST return `*types.HandoffError` (retiring conflicting prose that cites `SuspendTool(HumanHandoff, ...)`). The normative `FlowFunc` signature MUST include variadic `...FlowOption` parameters matching `core/flow.go`.

#### Scenario: FlowFunc and handoff declarations match shipped API
ID: `flow.handoff-and-flowfunc-parity`
- **WHEN** `flow` contracts are compared against `core/flow.go`, `core/types/errors.go`, and `core/tool_request_human.go`
- **THEN** `FlowFunc` accepts `...FlowOption` and human handoff is expressed exclusively via `*types.HandoffError`
