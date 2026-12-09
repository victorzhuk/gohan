## ADDED Requirements

### Requirement: Fixed-credential foreign models

A wrapper that adopts a foreign model already constructed and credentialed by its caller MUST NOT consult `ProviderKeySource`. It MUST accept only `PlatformKey`, MUST serve calls without a key lookup, MUST report an empty `Usage.KeyID`, and MUST reject a tenant-key mode at construction.

#### Scenario: foreign model serves without key lookup
ID: `model.foreign-model-no-key-lookup`
- WHEN a foreign model wrapper is constructed with `PlatformKey` and no `ProviderKeySource` is configured
- THEN construction succeeds, a call serves without any key lookup and `Usage.KeyID` is empty

#### Scenario: foreign model rejects tenant key modes
ID: `model.foreign-model-tenant-mode-rejected`
- WHEN a foreign model wrapper is constructed with `TenantKey` or `TenantOrPlatformKey`
- THEN it returns a nil model and an error before any model call or key lookup

## MODIFIED Requirements

### Requirement: Provider keys

Adapters MUST obtain credentials for every call from `ProviderKeySource` according to the profile's `Keys` mode. `PlatformKey` MUST use an empty tenant. `TenantKey` MUST use the tenant from `PrincipalFrom(ctx)` and fail closed on `ErrNoProviderKey`. `TenantOrPlatformKey` MUST use that tenant and fall back to the platform key only on `ErrNoProviderKey`, never on `ClassAuth`. Exception: a foreign-model wrapper serving a caller-credentialed model MUST NOT consult `ProviderKeySource`.

#### Scenario: tenant key selected
ID: `model.tenant-key-selected`
- WHEN a profile has `Keys: TenantKey` and the principal's tenant is `t1`
- THEN the adapter calls `ProviderKey(ctx, profile, "t1")` and sends that token, and `Usage.KeyID` is the credential's id

#### Scenario: missing tenant key fails closed
ID: `model.tenant-key-missing-fails-closed`
- WHEN `TenantKey` and the source returns `ErrNoProviderKey`
- THEN the call fails `Permanent` with `gohan.provider_key_missing`, no request reaches the provider and no platform key is used

#### Scenario: no fallback on auth error
ID: `model.no-fallback-on-auth-error`
- WHEN `TenantOrPlatformKey` and the tenant key is rejected with `ClassAuth`
- THEN the call fails with `gohan.provider_key_rejected` naming the key id and the platform key is not tried

#### Scenario: isolation per key
ID: `model.isolation-per-key`
- WHEN tenant `t1`'s key is rate-limited into an open breaker
- THEN calls for tenant `t2` on the same profile are unaffected

#### Scenario: key never in telemetry
ID: `model.key-never-in-telemetry`
- WHEN a call with a tenant key is traced, audited, recorded to a cassette and fails with a provider error
- THEN none of the outputs contains the token; the span carries `gohan.model.key_id` only

#### Scenario: key validated at build
ID: `model.key-validated-at-build`
- WHEN a platform key is invalid and the adapter implements `ProviderKeyValidator`
- THEN `Build` fails naming the profile
