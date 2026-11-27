## ADDED Requirements

### Requirement: Active run trusts the store clock

`ActiveRun` SHALL accept the store's liveness decision when `RunForSession` is available.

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
