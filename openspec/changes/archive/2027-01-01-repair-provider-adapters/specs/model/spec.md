## ADDED Requirements

### Requirement: Opaque reasoning signature channel and native compaction wire compatibility

Streamed model chunks MUST carry opaque reasoning signatures (such as Anthropic `signature_delta`) distinctly from human-readable `DeltaReasoning` text so multi-turn signatures round-trip without leaking bytes into reasoning display streams. Native compaction adapters MUST match their target provider's documented wire schema and replay format or refuse incompatible endpoints explicitly before transport.

#### Scenario: Opaque reasoning signature stays separate from reasoning text
ID: `model.reasoning-signature-separate`
- **WHEN** Anthropic streams thinking text followed by `signature_delta`
- **THEN** the next request preserves the exact signature on its original reasoning block. No signature bytes appear in `DeltaReasoning` or displayed text

#### Scenario: Native compaction matches endpoint wire contract
ID: `model.compaction-wire-compatible`
- **WHEN** OpenAI or Anthropic native compaction sends a request and replays its output
- **THEN** the captured request and replay match the provider fixtures in ADR-0257, use the selected credentials and refuse redirects
- **WHEN** the configured endpoint cannot support that protocol
- **THEN** the adapter returns an explicit error before sending a request
