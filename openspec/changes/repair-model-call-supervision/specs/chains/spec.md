## ADDED Requirements

### Requirement: Side-effect-free Explain sample

`Explain` SHALL use resolved profile, instructions, tool specs and sample history with the same prompt insertion and pure transforms as execution. Preview SHALL NOT call providers, uploads, stores or budgets. It SHALL represent unresolved blobs deterministically without loading them. Invoke user assembly only through an explicit safe preview contract. Without one, report the sample unavailable, not empty or successful.

#### Scenario: preview matches pure execution preparation
ID: `chains.preview-pure-match`
- **WHEN** a flow supplies a safe preview and execution receives the same pure assembly input
- **THEN** the sample matches the prepared execution request and retains prompt origins

#### Scenario: blob preview has no effects
ID: `chains.preview-blob-no-effects`
- **WHEN** resolved instructions contain a blob reference and `Explain` renders a supported preview
- **THEN** the sample represents the reference and no uploader, provider, store, or budget operation occurs

#### Scenario: effectful assembler has no preview contract
ID: `chains.preview-unavailable`
- **WHEN** a flow supplies an execution assembler without an explicit safe preview
- **THEN** `Explain` reports the sample unavailable and does not invoke that assembler
