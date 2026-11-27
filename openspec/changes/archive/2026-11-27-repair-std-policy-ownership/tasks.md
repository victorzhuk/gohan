# Tasks

## 1. Contracts and decisions

- [x] 1.1 Apply the chains, model, redaction, permission and release deltas. Register the six new IDs in the scenario ownership table once. Bind each to its listed owner.
- [x] 1.2 Record the grant refusal finding, sentinel ownership and joined identities in ADR-0218. Extend the permission Contract prose at spec sync without adding a Go declaration. Regenerate `docs/design/types.md` with `task spec:types` if public types change.

## 2. Chains

- [x] 2.1 Fix run-local hedge accounting and cancellation in `std/hedge` and wire the assembled `std.ModelChain`. Keep winner metering through `std/limit.Limits`. Use the actual served endpoint's price after fallback. Preserve cache marks and charge winner usage once.
- [x] 2.2 Allow both `KindUser` positions in `core/chains` without weakening ordering validation.
- [x] 2.3 Consolidate retry eligibility in `std/retry` and `std/route` without changing the `chains` error table or the `Retryable` comment. Preserve `chains.no-retry-after-first-chunk`.

## 3. Security and pricing

- [x] 3.1 Preserve `taint.substring-match`, `taint.short-untainted`, and `taint.matches-post-redaction`. Keep verbatim matching, `MinMatch`, and origin direction.
- [x] 3.2 Declare `core/permission.ErrGrantRefused` beside `GrantStore`. Make `std/permission.ErrGrantRefused` the same value. Return both `ErrGrantRefused` and `types.ErrInputInvalid` for the missing-store refusal in `validateScopeInput`. Extend the existing `core` binding for `permission.foreign-grant-store-required`. Assert both identities, `types.CodeInputInvalid`, HTTP 422, pending token, no grant, no tool execution, no journal entry and no audit write. Assert a negative TTL matches `ErrInputInvalid` but not `ErrGrantRefused`. Test the `std` alias identity. Preserve the scenario's origin and binding without registering another refusal.
- [x] 3.3 Share ledger usage pricing with `std/evals`. Preserve immediate judge retries and test usage deltas, cache writes, sandbox seconds, and provider-tool charges.
- [x] 3.4 Document that scoped-grant audit keys `ttl` and `expires_at` contain requested values, not the store's effective expiry. Keep the keys and `GrantStore` unchanged. In `core/scoped_approval_test.go`, resume a scoped approval above the standard store cap with controlled time. Assert the requested audit values and the capped stored expiry separately.

## 4. Scenario ownership

Each new ID has one owner. Existing scenarios retain their origin and bindings.

| New ID | Owner package | Behavior witness |
|---|---|---|
| `chains.hedge-loser-charged-from-run-ledger` | `std` | Assemble `std.ModelChain` with controlled endpoints, `std/limit.Limits`, real run ledgers and distinct nonzero prices. Test both winners, a primary served through fallback, delayed loser usage, concurrent runs, branch and tree totals, terminal cost, cancellation and early iteration stop. Assert each attempt uses its served endpoint's price and winner usage is charged once. Preserve `chains.hedge-loser-cancelled-and-charged` and `chains.hedge-single-journal-step`, including journal and replay behavior. |
| `chains.two-user-slots-validate` | `core/chains` | Validate both user slots in tool and model chains. Retain negative ordering controls. |
| `model.retry-and-failover-obey-error-table` | `std/route` | Compose fallback with retry. Test rate limit, transient before and after first chunk, version drift and wrapped errors against the chains table. Preserve `chains.no-retry-after-first-chunk`. |
| `redaction.token-collision-is-error` | `std/redact` | Preseed an internal map entry for the computed token with a conflicting entity. Assert `ErrTokenCollision`. |
| `permission.grant-ttl-capped` | `std/permission` | Store a grant above the TTL cap with a fixed clock. Assert its effective expiry is capped. |
| `release.judge-cost-matches-ledger` | `std/evals` | Compare judge usage deltas with real ledger costs for token, cache-write, sandbox and provider-tool prices. Assert immediate retry remains unchanged. |

## 5. Closure

- [x] 5.1 Run the targeted lanes named in this change's design.md. Confirm each new scenario has exactly one binding.
- [x] 5.2 Run `task lint`, `task spec` and `task test`. Keep this row open until all gates pass.
