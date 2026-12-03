## 1. Mailbox contract

- [x] 1.1 Admit `SignalCancel` for resumed runs in the memory and PostgreSQL stores. Extend `stores.signal-cancel-cross-pod` with an acquired resume lease, a refused steer and a drained cancel.
  - Evidence: `TestRunsMailbox` and `TestStoretestRuns` passed. PostgreSQL `TestRuns` passed `stores.signal-cancel-cross-pod` and `stores.mailbox-full` with `-tags full`.

## 2. Release acceptance

- [x] 2.1 Verify the recovered budget, completion hooks and cancellation through `Resume`. Run the store conformance scenario and regenerate the types index.
  - Evidence: `TestRecoveredRunCarriesCheckpointBudget`, `TestRecoveredRunLifecycleWiring` and `TestResumeTracksRunForCancel` passed with `-race`. `task spec:types` and `task spec:ledger` passed.
