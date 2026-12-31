## ADDED Requirements

### Requirement: Live run progress persistence

Live runs MUST persist turn, cost, token, and admitted tool-call progress at recoverable effect boundaries when the store implements `RunProgressRecorder`.

The `stores.Run` handle gains the `AdmittedCalls` field. A nil slice means admission progress is unknown, not zero.

#### Scenario: Recovery keeps live-run budgets across ordinary turn crash
ID: `limits.recovery-keeps-live-progress`
- **WHEN** a run started via `Send` records spend and a tool admission at a recoverable boundary, crashes mid-turn, and is recovered
- **THEN** recovery restores turns, cost, tokens and admitted call IDs for this run. Replaying a prepaid call consumes no second slot

### Requirement: MaxToolCalls stops before next model turn

Settling a tool batch that consumes the final `MaxToolCalls` slot MUST stop the run with `StopLimit` without starting another model turn.

#### Scenario: Reaching MaxToolCalls stops before next model turn
ID: `limits.max-tool-calls-stops-before-turn`
- **WHEN** a settled tool batch consumes the final allowed `MaxToolCalls` slot
- **THEN** the run terminates with `StopLimit` without issuing another model call

### Requirement: Resumed child charges parent cost tree

`LimitsState.ResumeBranch` MUST charge the parent's shared cost tree so parent `MaxCost` admission includes resumed child spend.

#### Scenario: Resumed child charges parent cost tree
ID: `limits.resumed-child-charges-parent-cost`
- **WHEN** a suspended child flow resumes and spends additional cost
- **THEN** the parent's `TreeCost` and `MaxCost` admission include the resumed child spend

### Requirement: Recipe deprecation redirects stay governed

Recipe deprecation redirects MUST re-enter applicable per-attempt governance middleware with single settlement at successor pricing.

#### Scenario: Recipe deprecation redirect stays governed
ID: `limits.recipe-redirect-governed`
- **WHEN** `RecipeModelFor` follows a deprecation redirect to a successor profile
- **THEN** the successor attempt passes through configured per-attempt middleware and settles once at successor pricing
