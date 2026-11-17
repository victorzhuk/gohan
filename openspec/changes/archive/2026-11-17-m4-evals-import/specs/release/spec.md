# release delta

## MODIFIED Requirements

### Requirement: Evals

The suite MUST fail on an unpinned dataset, and gate results MUST follow the delta bands with judge medians and shadow reports. `Import(ctx, h stores.History, opts ...ImportOption) ([]Case, error)` runs history through the `Redactor`. `FromFeedback(store stores.FeedbackStore, sessionID, name string)` reads `store.Feedback(ctx, sessionID)` by name. `IncludeOperator()` includes `types.OriginOperator`. Provenance rides `Case.Tags`. `gohan.eval.score` carries labels `flow`, `variant`, `judge`.

#### Scenario: dataset pinned
ID: `release.dataset-pinned`
- WHEN a dataset file changes but its recorded hash does not
- THEN the suite fails before any case runs

#### Scenario: delta gate bands
ID: `release.delta-gate`
- WHEN baseline is 0.90 and candidates score 0.84, 0.87 and 0.89
- THEN the results are Fail, NeedsReview and Pass respectively

#### Scenario: judge median and spread
ID: `release.judge-median`
- WHEN a judge returns 0.6, 0.9 and 0.85 for one case
- THEN the case score is 0.85 and it is flagged `Unstable`

#### Scenario: pairwise shadow report
ID: `release.pairwise-report`
- WHEN `evals.Shadow` runs 50 recorded inputs
- THEN the report has 50 rows each with score delta, tool-sequence diff, cost and latency for both flows

#### Scenario: import skips operator turns
ID: `release.import-skips-operator-turns`
- WHEN a session with operator turns is imported without `IncludeOperator()`
- THEN no operator turn becomes an expected output and the trajectory assertion ends at the last model turn before the handoff

#### Scenario: import redacts
ID: `release.import-redacted`
- WHEN a production session containing a phone number is imported
- THEN the case holds the pseudonymised value and the original tool sequence

#### Scenario: import from feedback
ID: `release.import-from-feedback`
- WHEN a session has `thumbs: false` on `m3` with a correction
- THEN `Import` with `FromFeedback(store, sessionID, "thumbs")` yields one case whose expected output is the redacted correction, whose provenance names the score, and whose `Tags` carry `feedback:thumbs`

#### Scenario: online sampling off the request path
ID: `release.online-sampling`
- WHEN `evals.Online{Rate: 0.1}` is installed and 1 000 runs finish
- THEN about 100 are judged, no `Done` is delayed by a judge call, and `gohan.eval.score` carries `flow`, `variant` and `judge`
