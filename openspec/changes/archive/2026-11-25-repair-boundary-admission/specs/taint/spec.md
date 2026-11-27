## ADDED Requirements

### Requirement: Per-request tool admission

The native conversation constructor SHALL apply the build trifecta rule to the combined base and per-request tool specs before it returns a conversation. It SHALL return `types.ErrTaintTrifecta` when the combined set has all three legs and no declared `TaintPolicy`.

#### Scenario: Per-request tools complete the trifecta
ID: `taint.per-request-tools-trifecta-checked`
- WHEN a flow without a taint policy has a private-read tool and receives an untrusted exfiltration tool per request
- THEN the constructor returns `types.ErrTaintTrifecta` and does not return a conversation

#### Scenario: Per-request tools with a policy
ID: `taint.per-request-tools-policy-admitted`
- WHEN the same combined set belongs to a flow with an explicit taint policy
- THEN the constructor admits the conversation

#### Scenario: Per-request tool without exfiltration
ID: `taint.per-request-tools-exfil-disabled`
- WHEN the frontend tool's server-side options disable exfiltration and the combined set has no other exfiltration leg
- THEN the constructor admits the conversation without a taint policy
