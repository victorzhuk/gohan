## ADDED Requirements

### Requirement: Host authentication for a server principal

The hosting application SHALL authenticate and authorize each request before it reaches an AG-UI SSE or WebSocket handler. `WithPrincipal` SHALL identify the principal used for all runs of that server instance. The host SHALL authorize each caller for that configured principal and the requested thread or run. The adapter SHALL NOT be described as resolving a per-request principal.

#### Scenario: Host denies a request
ID: `agui.host-authentication-boundary`
- WHEN host middleware denies a request to an AG-UI SSE or WebSocket route
- THEN the request does not reach the adapter handler

#### Scenario: Server principal is shared
ID: `agui.server-principal-scope`
- WHEN two authorized requests reach the same server instance
- THEN runs from both requests use that server instance's configured principal
