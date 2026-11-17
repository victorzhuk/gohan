# flow delta

## ADDED Requirements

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

## MODIFIED Requirements

### Requirement: Flow contract

The governed single-call recipes MUST be `Extract`, `Classify` and `Quarantine`. The composition recipes `Route`, `Pipeline`, `MapReduce`, `Fork`, `RAG`, `Judge` and `Refine` MUST compose them and the agent flow. `Quarantine[Out]` MUST be `Extract` restricted to untrusted content, offering no tool, and MUST return `Quarantined[Out]`: the decoded value with the origins of the blocks it was extracted from. The recording path MUST attach those origins to the recorded result blocks.

The implementation table MUST describe the shipped fan-out constructors and the typed retriever as follows:

| Constructor | Backend |
|---|---|
| `flow.MapReduce[In, Mid, Out](child, reduce, opts...)` | fan-out with `OnError` and `MaxParallelChildren` |
| `flow.Fork[In, Out](child, opts...)` | fan-out over inputs with ordered results |
| `flow.RAG[In, Out](stack, retriever types.Tool, answer Flow[[]Block, Out])` | governed retrieval as a `ContextProvider` around a flow |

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
