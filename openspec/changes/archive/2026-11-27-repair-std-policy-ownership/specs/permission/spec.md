## ADDED Requirements

### Requirement: Grant TTL over the cap is capped

Grant storage SHALL cap the TTL without refusing a grant solely because of the requested TTL.

#### Scenario: Store an over-cap grant
ID: `permission.grant-ttl-capped`
- WHEN a grant is stored with a TTL above the policy cap
- THEN the stored TTL equals the cap and no error is returned

## MODIFIED Requirements

### Requirement: Scoped grant lifetime is the grant store's policy

A stored grant's lifetime MUST be capped by the bound grant store's policy and MUST NOT be set by a driver default. A scoped approval with no bound grant store MUST fail closed. Its error MUST match both `core/permission.ErrGrantRefused` and `types.ErrInputInvalid`. The `std/permission` sentinel MUST be the same value. Scope shape refusals MUST NOT match `ErrGrantRefused`.

The audit keys `ttl` and `expires_at` MUST describe requested values, not the store's effective expiry.

#### Scenario: scoped approval without a grant store fails closed
ID: `permission.foreign-grant-store-required`
- WHEN a resume delivers `ApproveScope(2h)` for a foreign call and the stack bound no grant store
- THEN the resume matches `ErrGrantRefused` and `ErrInputInvalid`, retains the input-invalid transport code, leaves the token pending, and produces no grant, tool execution, journal entry or audit write
