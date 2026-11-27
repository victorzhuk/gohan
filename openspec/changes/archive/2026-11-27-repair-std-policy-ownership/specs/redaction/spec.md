## ADDED Requirements

### Requirement: Token collision is an error

Redaction SHALL refuse collisions between distinct canonical values.

#### Scenario: One token identifies distinct values
ID: `redaction.token-collision-is-error`
- WHEN redaction finds an existing token entry with a different canonical value
- THEN it returns `ErrTokenCollision` without replacing the entry
