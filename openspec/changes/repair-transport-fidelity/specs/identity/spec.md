## MODIFIED Requirements

### Requirement: HTTP transport authentication

`httpapi.NewHandler` MUST panic without an `Authenticator`. Authenticate before routing every request. Set the verified `Principal` and `Credential` in context; `Stack` checks scopes. Explicit authenticator infrastructure failures MUST return a fixed 503 without exposing the cause. Other auth errors and principals missing subject or tenant MUST return `401 gohan.no_principal`. Neither failure path may call `Stack` or serve an anonymous principal.

#### Scenario: HTTP authenticator required
ID: `identity.http-authenticator-required`
- WHEN `httpapi.NewHandler` is built without an `Authenticator`, or the authenticator returns an unclassified error for a request
- THEN construction panics in the first case and the request answers `401 gohan.no_principal` in the second, and no `Stack` method runs

#### Scenario: HTTP authenticator infrastructure failure
ID: `identity.http-auth-infrastructure-error`
- WHEN the authenticator returns an explicitly classified infrastructure error
- THEN the request receives a fixed 503 problem without the underlying error and no `Stack` method runs
