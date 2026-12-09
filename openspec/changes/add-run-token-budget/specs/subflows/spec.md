## MODIFIED Requirements

### Requirement: Propagation

Parent cancellation MUST propagate to the child. An eligible synchronous native child MUST use its call-boundary run and session. Only recorded `LimitWarning` events with a finite ratio MAY cross to the parent. Live and replayed parent records MUST carry the same `RootRunID`, `ParentRunID`, `ChildRunID`, and `Depth`; `RunID` MUST identify the parent partition. Other child events MUST stay local.

#### Scenario: cancellation
ID: `subflows.cancel-propagates`
- WHEN the parent ctx is cancelled while a child runs a `ReadOnly` tool
- THEN the child stops at its next safe point and the parent observes cancellation

#### Scenario: child events in parent stream
ID: `subflows.child-events`
- WHEN a synchronous native child records a `MaxCost` warning and a client consumes the parent's event stream
- THEN live and replayed streams carry the warning with the actual child run ID, `ParentRunID` set, and `Depth == 1`
- AND the warning carries no child tool arguments, results, or suspension tokens, and only the parent emits the final `Done`
