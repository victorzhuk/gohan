## ADDED Requirements

### Requirement: Retry and failover follow the chain error table

Retry and failover SHALL follow the `chains` error table. A rate limit SHALL NOT retry the same endpoint. A transient error SHALL retry only before the first chunk. Version drift SHALL allow failover without retry. Other error classes retain their existing policies.

#### Scenario: Retry and failover honor the chain contract
ID: `model.retry-and-failover-obey-error-table`
- WHEN a model returns a rate limit, transient error or version drift
- THEN retry and failover follow the `chains` error table and do not retry after the first chunk
