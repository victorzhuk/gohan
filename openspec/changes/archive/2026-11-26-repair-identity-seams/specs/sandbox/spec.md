## ADDED Requirements

### Requirement: E2B drains are bounded

E2B response drains SHALL read no more than 64 KiB and SHALL close the body.

#### Scenario: Bound a response drain
ID: `sandbox.e2b-drain-bounded`
- WHEN an envd or client response is drained
- THEN at most 64 KiB are read and the body is closed

### Requirement: Docker IPv4 private ranges match the egress policy

Docker SHALL classify `100.64.0.0/10` as private IPv4 space. IPv4 link-local destinations SHALL remain denied under `AllowPrivate`, including when explicitly allowlisted. This requirement makes no claim about IPv6 firewall enforcement.

#### Scenario: Classify shared IPv4 space
ID: `sandbox.docker-cgnat-private-range`
- WHEN a workspace reaches an address in `100.64.0.0/10`
- THEN Docker denies it under `DenyPrivate` and admits it under `AllowPrivate`

#### Scenario: Deny IPv4 link-local under private access
ID: `sandbox.docker-link-local-denied`
- WHEN a workspace under `AllowPrivate` reaches an IPv4 link-local address, including an explicitly allowlisted address
- THEN Docker denies the connection
