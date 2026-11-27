## ADDED Requirements

### Requirement: Foreign suspension records the backend version

The checkpoint SHALL record the suspending runtime's `BackendVersion` at suspension time, including through wrappers.

Apply the compatibility rules below to the main `runtime` Contract's Native resume-strategy paragraph. Preserve empty/empty native resume. Validate before token consumption.

#### Scenario: Checkpoint records the foreign backend version
ID: `runtime.foreign-checkpoint-records-backend-version`
- WHEN a version-reporting foreign runtime suspends
- THEN the stored checkpoint carries that version in `BackendVersion`

### Requirement: Same-version foreign resume stays native

Before consuming a token, the driver SHALL decode the envelope and check the pinned runtime's backend version. Matching versions resume natively if the available decoder accepts the bytes. No decoder means a version-only check. Ordinary native empty/empty versions bypass the decoder. A mismatch or rejected backend triggers agent replay or graph refusal. Corrupt envelopes are refused.

#### Scenario: Resume under the same backend version
ID: `runtime.foreign-resume-same-version-native`
- WHEN a checkpoint written under version V resumes under its pinned effective runtime reporting V
- THEN the plan is native when the available backend decoder accepts its bytes
- AND `gohan.resume.fallback_replay` does not increment
- AND empty/empty versions preserve native resume
- AND legacy empty to versioned foreign, mismatched versions, and invalid backend bytes replay agents or refuse graphs
- AND corrupt checkpoint envelopes are refused separately
- AND each refused graph token remains unspent

### Requirement: Fresh foreign run reports ledger cost

The terminal event SHALL use run-tree ledger totals for fresh and recovered foreign runs.

#### Scenario: Fresh foreign run spends ledger resources
ID: `runtime.foreign-done-reports-cost`
- WHEN a fresh foreign run spends cost or sandbox seconds
- THEN `Done.Cost` and `Done.Usage.SandboxSeconds` equal the run ledger's tree totals, as they do after recovery

### Requirement: Suspended batch encode failure surfaces

The driver SHALL treat a suspended-batch encoding failure as terminal. The error SHALL wrap only the encoding cause. The suspension reason SHALL appear only as diagnostic text without its token or payload. The error SHALL NOT unwrap to `*types.SuspendError`. The driver SHALL preserve the encode error's problem mapping.

#### Scenario: Encoding a suspended batch fails
ID: `runtime.suspended-batch-encode-error-surfaces`
- WHEN encoding a suspended-batch continuation fails during a run
- THEN the observable error wraps the encode cause and records the suspension reason as diagnostic text
- AND the error does not match `*types.SuspendError`
- AND the failed run releases its lease without a new token, checkpoint, or suspension event
- AND an enclosing parent receives an ordinary failed sub-flow result without a new parent token
