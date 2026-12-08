## 1. Breaker and router

- [x] 1.1 Stop consuming half-open probes on candidate reads; acquire the probe only when an attempt consumes the provider iterator, one reservation per provider invocation, a retry re-probing. Prove `routing.candidates-preserve-probe`, `routing.denied-candidate-keeps-probe` and `routing.all-candidates-denied-terminal` in `std/route`; keep `routing.latency-class-breaker-order` green.
- [x] 1.2 Make breaker accounting cancellation-neutral in the fallback and the breaker, testing caller cancellation, caller-deadline expiry, provider timeout and error-free iteration end as separate cases, with only the cancelled attempt releasing its reservation. Prove `routing.cancellation-preserves-breaker` in `std/route`.

## 2. Hedge policy and budget

- [x] 2.1 Add `HedgePolicy.Disabled`, resolve zero and negative `Budget` to the 0.05 default, skip extra attempts without run identity and without allocating a bucket, and refuse per run when `CostTags` resolve a zero rate while the policy stays enabled. Prove `chains.hedge-disabled`, `chains.hedge-requires-run-identity` and `chains.hedge-zero-tag-refusal` in `std/hedge`; keep `chains.hedge-budget-cap` green.
- [x] 2.2 Bound bucket bookkeeping so the spend path never scans every known run, entries stay within a fixed cardinality bound under churn, and a returning run starts from a fresh bucket. Prove `chains.hedge-budget-bookkeeping-bounded` in `std/hedge` by measuring entry and operation counts at two bounded loads with a fake clock and a returning run.

## 3. Hedge pipeline and cancellation

- [x] 3.1 Route the extra attempt through the same admission, stream supervision and breaker accounting as the primary, and re-check hedge admission at fire time against the live primary endpoint and closed-breaker eligibility, including a fallback that retargets the primary before the timer fires. Prove `chains.hedge-secondary-pipeline` and `chains.hedge-skips-live-primary-endpoint` in `std/hedge`. Keep `model.bulkhead-hedge-admission` green in `std/limit` by updating it to carry run identity and drive the assembled chain — no manually wrapped secondary — with a saturated secondary slot, an observable hedge timeout and breaker accounting.
- [x] 3.2 Surface the caller's context error when a hedged call is cancelled, covering cancellation before selection, after selection with the winner stream open, and consumer stop, asserting the terminal error where applicable, loser pump completion and slot release. Prove `chains.hedge-cancel-surfaces-error` and `chains.hedge-cancel-after-selection` in `std/hedge`.

## 4. Chain composition

- [x] 4.1 Assemble the canonical per-endpoint pipeline in the standard model chain, compose endpoint chains over the chain terminal, and wrap stack middleware outside the flow chain. Prove `chains.standard-chain-canonical-order` in `std` and `core` by tracing default and custom chains with two providers and a terminal spy that records middleware order and candidate identity, and replace the obsolete `fallback-step-bound-only-with-endpoint-chain` assertion that requires the fallback unbound by default; keep `chains.two-user-slots-validate` and `chains.model-step-declares-applies` green.
- [x] 4.2 Hold exactly one admission slot per provider invocation: release during retry backoff, reacquire before the provider is re-entered, and never two live slots at cap one. Prove `chains.retry-backoff-releases-admission` and `chains.admission-cap-one-single-slot` in `std`; keep `model.bulkhead-retry-readmission` green.

## 5. Retry-After cap

- [x] 5.1 Cap the honoured `Retry-After` at the policy maximum and the call deadline, waiting exactly the effective cap for both cap orderings, refusing to start a retry at the deadline, and resolving a nonpositive maximum to the documented default. Prove `model.retry-after-capped` in `std/retry` with fake time; keep `model.retry-after-valid-delay` green.

## Landing corrections

- [x] Fix probe ownership and fallback. Prove plain fallback cannot enter a held half-open endpoint, a failed probe reopens before another entry, an older attempt cannot release another probe, and a post-chunk refusal never switches provider.
- [x] Restore native continuation and shared admission. Prove selected endpoint dispatch without a stack, downstream middleware, outer middleware errors and lifetime, routed and direct contention on the same cap-one key, and successor entry after primary admission releases.
- [x] Coordinate hedge endpoint entry and recheck the closed breaker after a wait. Prove the branches cannot overlap on one endpoint, the secondary cannot take a probe, and caller cancellation wins over a buffered provider error.
- [x] Honor capped provider delay on the standard retry path. Prove exponential backoff remains without provider delay, standalone retry behavior is unchanged, and no retry starts at the deadline.

## 6. Sync

- [x] 6.1 Register the new scenario IDs in `openspec/scenarios.json` and run `task spec:types`.
- [x] 6.2 Run `task lint`, `task spec` and `task test` (`-short`); all gates green.
