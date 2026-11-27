## ADDED Requirements

### Requirement: Publication reconciliation memoizes validated publications

Reconciliation SHALL validate every loaded publication before each provider call. It SHALL skip sink publication only for a previously validated identical payload published successfully in the same run. A changed checksum or conflicting payload with the same identity SHALL block the provider. Partial sink failures SHALL be retried idempotently. Recovery SHALL start a fresh memo.

#### Scenario: Multiple calls share publication reconciliation
ID: `context.publication-reconciled-once-per-run`
- WHEN a run makes multiple provider calls with an unchanged durable publication
- THEN each call validates the loaded publication and the sinks receive one successful publication
- AND a changed checksum or same-ID conflict blocks the provider
- AND a partial sink failure retries idempotently and recovery uses a fresh memo
