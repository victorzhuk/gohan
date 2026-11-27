# ADR-0218: Standard policy accounting and ownership

Date: 2026-11-27
Status: Accepted (repair-std-policy-ownership)

## Context

Hedge accounting captured a ledger at construction and could attribute usage to the wrong endpoint. Chain validation rejected the second user slot. Retry and failover used separate eligibility rules, and judge pricing omitted usage the run ledger charged. A scoped approval without a grant store reported malformed input without identifying the grant refusal.

## Decision

- **Hedge accounting.** `std/hedge` reads the run ledger from the call context. Remove `WithLedger`. The limit step settles the forwarded attempt. The hedge charges every other attempt's last reported usage once at its served price as `gohan.usage.hedge_loser`, with the call context, before the iterator returns. Elect the winner before attributing buffered usage and forward its pre-body items. At election, cancel only the loser. Shutdown, cancellation and an early consumer stop cancel every attempt and join both pumps.
- **Served endpoint.** `core/chains.Attempt` records the serving profile for one attempt. The limit step installs a record if none exists and reads it at settlement. Fallback records each endpoint it tries. The hedge gives each attempt a fresh record seeded with its endpoint. Fallback inside an attempt updates only that record. The hedge publishes only the winner's served profile to the outer record and records its name in the journal.
- **Winner metering.** `std/limit.Limits` settles forwarded usage at the recorded profile's price, or its configured price if no profile was recorded. It preserves cache-mark folding and limit checks. It marks the attempt as metered, so a limit step inside the hedge does not cause the primary to be charged twice.
- **Assembly.** `std.ModelChain` binds fallback only through `WithEndpointChain`. Compose the limit step outside the chain.
- **Two user slots.** Tool and model chains do not treat repeated `KindUser` steps as duplicate kinds. Ordering rules are unchanged.
- **Error table.** `std/retry.Eligible` owns the `chains` error table. `ClassTransient` retries and fails over. `ClassRateLimited` and `ClassVersionDrift` fail over without retry. Other classes do neither. Retry, fallback and the breaker share this lookup. `types.ModelError.Retryable`, its comment, context overflow and successor routing are unchanged.
- **Redaction collision.** An existing token entry with a different canonical value returns `ErrTokenCollision` and is not replaced. Taint matching stays verbatim. `MinMatch` and origin direction are unchanged. There is no kind-blind canonicalization.
- **Grant refusal.** `validateScopeInput` returned only `types.ErrInputInvalid` when a scoped approval had no bound grant store. `std/permission.ErrGrantRefused` was declared but never returned. Declare `core/permission.ErrGrantRefused` beside `GrantStore` and expose the same value from `std/permission`. Join both identities before token consumption and execution. `types.ProblemOf` retains `gohan.input_invalid` and HTTP 422. The grant sentinel needs no error-catalog row because it travels with `ErrInputInvalid`. Invalid scope shapes still match only `ErrInputInvalid`.
- **Grant TTL.** The store caps the requested TTL without refusing the grant. The `granted_by_scope` audit keys `ttl` and `expires_at` describe the request. The stored expiry can be earlier.
- **Judge pricing.** `chains.UsageCost` prices tokens, cache writes with or without socialization, sandbox seconds and provider-tool calls. The run ledger and `std/evals` share it. `cheapestProfile` still selects profiles. Judge retries stay immediate.

## Consequences

- Loser usage charges the run ledger without a constructor option. No production caller passed `WithLedger`.
- The limit step settles at the served endpoint's price when hedge or fallback reports it.
- Removing `hedge.WithLedger` is a v0 break. `std/permission.ErrGrantRefused` changes identity to the core sentinel.

## References

- `openspec/specs/chains/spec.md`, `openspec/specs/model/spec.md` - chain ordering, hedge accounting and error policy.
- `openspec/specs/redaction/spec.md`, `openspec/specs/permission/spec.md`, `openspec/specs/release/spec.md` - collision refusal, grant ownership and judge costs.
- `std/hedge`, `std/limit`, `std/route`, `std/retry`, `core/chains` - endpoint accounting.
- `core/permission`, `core/resume.go`, `std/evals` - grant refusal and judge accounting.
