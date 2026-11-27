## ADDED Requirements

### Requirement: Judge usage uses ledger pricing

Judge cost SHALL follow the run ledger's usage pricing rule. Judge retries SHALL retain their immediate retry timing.

#### Scenario: Judge usage uses ledger pricing
ID: `release.judge-cost-matches-ledger`
- WHEN a judge reports usage including token, cache-write, sandbox or provider-tool usage
- THEN its cost equals the ledger cost for the same usage and pricing
