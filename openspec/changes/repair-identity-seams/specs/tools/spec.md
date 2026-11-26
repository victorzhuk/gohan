## ADDED Requirements

### Requirement: Host allow patterns match one label per wildcard

Host patterns SHALL contain case-insensitive literal DNS labels or a whole-label `*` wildcard. A wildcard SHALL match exactly one label. Optional ports SHALL match exactly. Partial-label wildcards and the metacharacters `?`, `[`, `]` and backslash SHALL be rejected.

#### Scenario: Wildcard does not span labels
ID: `tools.egress-host-wildcard-single-label`
- WHEN the allow list holds `*.example.com`
- THEN `a.example.com` is allowed and `a.b.example.com` is refused
- WHEN a pattern contains an unsupported metacharacter or a partial-label wildcard
- THEN the pattern is rejected and cannot grant access
