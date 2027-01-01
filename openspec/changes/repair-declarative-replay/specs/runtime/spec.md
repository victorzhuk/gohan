## ADDED Requirements

### Requirement: CallFlow admission rejects cycles

Definition admission MUST reject a `CallFlow` graph that contains a cycle before execution begins, and recursive invocation MUST enforce a depth bound so a malformed graph ends at a run limit instead of exhausting process resources.

#### Scenario: Cyclic CallFlow graph is rejected at admission
ID: `runtime.callflow-cycle-rejected`
- **WHEN** a definition whose `CallFlow` targets form a cycle is admitted
- **THEN** admission fails with a bounded error before any step executes, and a graph that escapes admission terminates at the depth bound
