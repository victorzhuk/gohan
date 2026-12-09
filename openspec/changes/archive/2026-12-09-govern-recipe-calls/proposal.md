# Proposal

## Why

`RecipeModel` supplies stack middleware and attempt admission, but passes a nil flow chain. Its successor path resolves directly to an admitted attempt. Extract drains output without exposing usage, and the recipe consumer has no ledger of its own. A recipe therefore cannot run a flow's model policy, cannot price a successor correctly, and cannot report what it spent.

## What Changes

- Add `std/flow.WithFlow(name)` and `Stack.RecipeModelFor(profile, flow)`. `Stack.RecipeModel` keeps its signature and its profile-only result. Selection is explicit and validated at construction; no flow policy is inferred from a profile.
- Run the selected flow chain, then the stack middleware, around both the primary attempt and the redirect. Move `deprecatedRoute` inside the limit step, so each attempt settles once and a redirect settles at the successor's pricing.
- Validate a successor request against the successor's capabilities before provider entry; refuse an incompatible redirect as `ClassPermanent` instead of sending the primary request unchanged.
- Redirect once per attempt. A repair restarts at the selected primary, and a second deprecation ends the invocation.
- Inherit the run's ledger and resolved bounds when present; otherwise create one fresh ledger from the selected flow's resolved bounds. The consumer never charges.
- Add an optional invocation-context usage recorder: one record per ledger charge, carrying profile, settled usage, pricing, cost and a reported flag. The recorder never charges.
- Emit one chat span per provider attempt with its terminal outcome and reported usage, and keep prompt content and credentials out of span attributes.
- Apply the policy to `Extract`, `Classify` and `Quarantine`. `Judge`, `Title` and declarative callers keep profile-only construction. `Quarantine` keeps its no-tool rule and origins.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `flow`: define recipe policy selection, successor redirect and compatibility, limits inheritance, accounting ownership, usage recording, attempt telemetry and caller scope.

## Impact

Affects core model resolution (`RecipeModelFor` composition order) and `std/flow` construction and stream consumption. Existing recipe signatures and profile-only construction remain supported; the new entry point and options are additive. Limits and recording ride the invocation context, so no handle keeps mutable accounting state. The changelog records the additive options.