# Tasks

Implement after coordinating with `repair-native-run-limits`. Configure valid limits in every affected native fixture.

## 1. Backend resolution

- [x] 1.1 Resolve explicit recovery registrations before derived native runtimes in stale, consumed and preempted paths. Keep foreign and unknown flow behavior. Use the chosen runtime for decoding and driving.
- [x] 1.2 Exercise each path, explicit overrides, foreign registration and missing backends. Update affected examples and fixtures with valid limits. Remove redundant example registrations only when the derived path is exercised.

## 2. Decision parity and idempotency

- [x] 2.1 Route consumed chained decisions through the child. Preserve re-suspension, parent settlement, history reload, principal and approval lineage.
- [x] 2.2 Match live edit semantics for the active request, approval generation and invalidation. Preserve tail arguments and native continuation consistency.
- [x] 2.3 Test delivery, approval, rejection, edit and repeated suspension against live resume. Inject crashes before and after child completion and parent settlement. Assert no duplicate effects or results.

## 3. Sweep and cancellation

- [x] 3.1 Join per-run failures across all passes. Preserve discovery and cleanup errors, expected race refusals, ordering and cancellation. Count and report non-race reclaim and resume-lease failures once per failed operation.
- [x] 3.2 Test later candidates, multiple failures, discovery failure, cleanup failure, expected contention and cancellation. Verify consumed decisions remain recoverable.
- [x] 3.3 Correct shadow cancellation for local and cross-instance lookup. Test authorization, signaling, primary lease waiting and shadow isolation.

## 4. Contracts and closure

- [x] 4.1 Implement the recovery and runtime spec deltas. Register and bind their scenario IDs. Preserve existing scenario bindings and witnesses.
- [x] 4.2 Add an ADR with an available identifier. Update architecture and changelog. Regenerate the types index where required.
- [x] 4.3 Run `task lint`, `task spec`, and `task test`. Run targeted recovery and cancellation tests, the examples lane and the root race leg. Confirm named scenarios execute and assertions cover their claims.