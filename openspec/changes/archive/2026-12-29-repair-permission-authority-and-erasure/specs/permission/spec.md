## ADDED Requirements

### Requirement: Invalid confidence and decider errors fail closed

The permission gate MUST treat non-finite or out-of-range `Decision.Confidence` as `Ask`. A valid standing grant MAY resolve that `Ask`. An invalid minimum-confidence option MUST fall back to `1`, so only valid confidence equal to `1` meets the threshold. When a decider returns an error, the gate MUST return `Ask` even when a standing grant matches.

#### Scenario: Invalid confidence asks instead of allowing
ID: `permission.invalid-confidence-asks`
- **WHEN** no standing grant matches and a decider returns `Allow` with confidence outside `[0, 1]` or non-finite confidence, or a valid confidence below the fallback threshold of `1`
- **THEN** the permission gate fails closed with `Ask` and does not invoke the tool

#### Scenario: Decider error beats standing grant
ID: `permission.decider-error-beats-grant`
- **WHEN** a matching standing scope grant exists and the decider returns an error
- **THEN** the permission gate returns `Ask` instead of upgrading the failure to `Allow`

### Requirement: Approval evaluator separation and queue safety

`std/permission` `Evaluator` MUST enforce `SeparateFromOriginator` regardless of `RiskTier` and require non-empty subject/owner on owner fallback. `ExpiryQueue` MUST advance escalations by a positive step from the later of the current expiry or the current time. Queue operations MUST be safe for concurrent callers, and `Cancel` and `Resolve` MUST remove pending entries. `PendingLimiter.Release` MUST remove zero-count keys.

#### Scenario: Separation applies across all risk tiers
ID: `permission.separation-all-tiers`
- **WHEN** an originator attempts to approve a `RiskMedium` request whose policy sets `SeparateFromOriginator`
- **THEN** approval is refused
