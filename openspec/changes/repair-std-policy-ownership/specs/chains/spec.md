## ADDED Requirements

### Requirement: Hedge loser usage is charged from the run ledger

The hedge SHALL charge each attempt once to the originating run at the served endpoint's price, including after fallback. The existing limit accounting path SHALL settle winner usage. The hedge SHALL cancel only the loser and settle its reported work before terminal cost is published. Cancellation SHALL preserve partial usage. Pumps SHALL terminate when the consumer stops iteration.

#### Scenario: A standard model chain charges the hedge loser
ID: `chains.hedge-loser-charged-from-run-ledger`
- WHEN an assembled standard chain hedges using endpoints with distinct nonzero prices
- THEN the correct run ledger and terminal cost include each attempt's usage once at its served endpoint's price for either winner

### Requirement: Two user slots validate

Chain validation SHALL allow both user positions defined in the chain order.

#### Scenario: Both user slots are populated
ID: `chains.two-user-slots-validate`
- WHEN a tool chain or model chain holds two `KindUser` steps in the drawn positions
- THEN validation passes
