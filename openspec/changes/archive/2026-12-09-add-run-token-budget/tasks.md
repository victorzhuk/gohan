## 1. Specification

- [x] 1.1 Register `limits.token-budget-abort`, `limits.token-budget-counts-cache`, `limits.token-budget-tree`, `limits.token-budget-warning-scope`, `limits.token-budget-warning-relay`, `limits.token-budget-equality`, `limits.token-budget-precheck`, `limits.token-budget-recipe-settlement`, `limits.token-budget-failed-attempt`, `limits.token-budget-redirect-pricing`, `limits.token-budget-hedge-loser`, `limits.token-budget-recovery-seed`, `limits.token-budget-optout`, `limits.token-budget-overlap`, `limits.token-budget-baseline-zero`, `limits.token-budget-unset` and `limits.token-budget-negative-rejected` in `openspec/scenarios.json` as proposed with `origin: "add-run-token-budget"`.
- [x] 1.2 ADR-0243 is already staged in `docs/adr/0243-run-token-budget.md`. This row references that file and checks it at sync; it does not record a second ADR. At sync, add `MaxTotalTokens int` to the `RunLimits` contract block in `openspec/specs/limits/spec.md`, extend the defaults prose with its zero, warning, abort and recovery rules, and regenerate `docs/design/types.md` with `task spec:types`. Verify `openspec validate add-run-token-budget --strict`.
- [x] 1.3 Cover the carried-forward resolver IDs `limits.override-option-order`, `limits.override-zero-semantics`, `limits.native-no-implicit-bounds` and `limits.preset-optout-explicit-bounds` with one regression task in `core/run_limits_scenarios_test.go`. Do not register them again and do not change their recorded origins.

## 2. Accounting and enforcement

- [x] 2.1 Add `RunLimits.MaxTotalTokens` in `core/types/limits.go`. Reject negatives in `rejectInvalidLimits` and keep zero unbounded in `resolveLimits`, including over a positive baseline. Cover `limits.token-budget-negative-rejected`, `limits.token-budget-unset` and `limits.token-budget-baseline-zero`.
- [x] 2.2 Make `Usage.InputTokens` disjoint: subtract cached input and cache writes from the OpenAI prompt total, and keep a cache mark filling only an unreported category. Cover `limits.token-budget-overlap`.
- [x] 2.3 Count tokens in `(*LimitsState).charge` beside cost, over the run, tree and subtree ledgers, and normalize there so every charge site shares one arithmetic. Track the soft warning per limit name; abort in `afterCharge` and `ChargeModelCall`. Cover `limits.token-budget-abort`, `limits.token-budget-counts-cache`, `limits.token-budget-equality`, `limits.token-budget-precheck` and `limits.token-budget-warning-scope`.
- [x] 2.4 Record the successor with `Attempt.Serve` before settlement and settle once at its pricing. Count failed attempts, cancelled attempts and hedge losers once. Cover `limits.token-budget-redirect-pricing`, `limits.token-budget-failed-attempt`, `limits.token-budget-hedge-loser` and `limits.token-budget-recipe-settlement` with exact cost and token totals.
- [x] 2.5 Extend `childRelayable` to relay any finite `LimitWarning`, keeping the name and ratio only. Cover `limits.token-budget-warning-relay`.
- [x] 2.6 Refuse tool calls in `std/limit.ToolLimits` when the tree token total is above the bound. Share the token ledger with children. Cover `limits.token-budget-tree`.
- [x] 2.7 Persist the root's token total. Restore it once across nested resume and recovery. Preserve whether each run emitted its token warning. Cover `limits.token-budget-recovery-seed` across a fresh stack and check nested admission, cumulative settlement and repeated suspension.
- [x] 2.8 Verify that `WithoutLimits()` drops settlement and automatic subflow token checks while leaving the bound visible in `Explain`. Keep bare boundary enforcement and explicitly composed steps. Cover `limits.token-budget-optout`.
- [x] 2.9 Extend `limits.limits-under-foreign-backend` to the token bound on both foreign backends: the eino flow and the adk-go flow under `engines.adkgo-limits-foreign`.

## 3. Release

- [x] 3.1 Add an `[Unreleased]` root module entry in `CHANGELOG.md` for `RunLimits.MaxTotalTokens`, and state the cached-input single-counting correction.
- [x] 3.2 Run `task lint`, `task spec`, `task test` and `task api:check`. Review the exported-surface diff separately.