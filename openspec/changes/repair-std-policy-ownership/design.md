# Design

## Chains

Resolve the ledger from the call context, not a constructor-captured run. Price each attempt using its served endpoint's pricing, including a primary served through fallback. Wire pricing through `std.ModelChain` and the hedge step. Preserve `std/limit.Limits` as the winner usage accounting path. It must settle forwarded winner usage at the actual served price without a second charge. Preserve its cache marks and limit accounting.

Determine the winner before attributing buffered usage. Preserve pre-body usage from either winner. Cancel only the loser. Drain reported loser usage with the originating run ledger and context. Settle already-reported loser work before publishing terminal cost. Preserve partial usage on cancellation and stop both pumps when the consumer ends iteration. Never charge winner usage twice.

Exercise a real assembled chain with controlled provider responses, `std/limit.Limits`, and a real ledger. Test primary and secondary wins with distinct nonzero rates, delayed loser usage, concurrent runs sharing a chain, branch and tree totals, cancellation and early consumer stop. Include a primary win served by a differently priced fallback. Assert the terminal cost and each branch charge, including one winner charge. Preserve `chains.hedge-loser-cancelled-and-charged`, `chains.hedge-single-journal-step`, `chains.fallback-charged`, and `chains.no-retry-after-first-chunk`, including replay without provider calls.

Allow `KindUser` in both duplicate-kind validator checks. Preserve other ordering checks.

Use the `chains` error table as authority. Rate limits do not retry the same endpoint. Transient errors retry only before the first chunk. Version drift can fail over without retry. Do not broaden these cases into context overflow or successor handling. Preserve wrapped error identity.

## Value identity

Keep taint matching verbatim over post-redaction untrusted history. Preserve the `MinMatch` short-value rule and origins. The untrusted history precedes the candidate argument. A later call does not retroactively taint a result.

`std/redact.canonical` normalizes phone and card values to digits, and trims and case-folds other kinds. Taint matching has no entity kind. Do not add a kind-blind canonicalization API or alternate-spelling rule.

Exercise `ErrTokenCollision` in `std/redact` with an internally preseeded conflicting entry for the computed token. Do not require a brute-force collision or public token override.

## Permissions and names

`core/resume.go` currently returns `types.ErrInputInvalid` alone for scoped approval without a bound grant store. Declare `ErrGrantRefused` beside `GrantStore` in `core/permission`. Make `std/permission.ErrGrantRefused` refer to that same value. Return both identities from `validateScopeInput`, before token consumption and execution. `types.ProblemOf` must retain `types.CodeInputInvalid` and HTTP 422. Invalid scope shapes retain `ErrInputInvalid` without `ErrGrantRefused`.

At spec sync, extend the `core/permission` Contract prose to name the sentinel and the equivalent `std/permission` value. Do not add a sentinel declaration to its Go contract block. Preserve the inherited `permission.foreign-grant-store-required` origin and binding. Record the finding and joined identity in ADR-0218.

The scoped grant audit keys `ttl` and `expires_at` describe the requested TTL and requested expiry. The bound store can cap the effective expiry independently. Document this distinction without renaming audit keys or changing `GrantStore`. Test an over-cap scoped resume against both its audit values and the stored effective expiry.

## Schedules and cost

Share the ledger's usage pricing with online judge accounting. Preserve cache-write, provider-tool and sandbox pricing semantics. Do not migrate `cheapestProfile`, which selects profiles rather than pricing usage. Preserve immediate judge retries.

## Verification

Run targeted tests for `core/chains`, `std/hedge`, `std`, `std/route`, `std/retry`, `std/redact`, `std/permission`, and `std/evals`. Run the application gates in the closure tasks. The tests require controlled responses and real accounting state, not a provider conformance call without a ledger.
