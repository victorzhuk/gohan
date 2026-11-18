# identity delta

## ADDED Requirements

### Requirement: HTTP transport authentication

`httpapi.NewHandler` MUST panic without an `Authenticator` and MUST NOT serve an anonymous principal. The authenticator MUST run before routing on every request. Transport code MUST set the verified `Principal` and `Credential` in the request context. The `Stack` checks scopes. An authentication error MUST return `401 gohan.no_principal` without invoking a `Stack` method.

#### Scenario: HTTP authenticator required
ID: `identity.http-authenticator-required`
- WHEN `httpapi.NewHandler` is built without an `Authenticator`, or the authenticator returns an error for a request
- THEN construction panics in the first case and the request answers `401 gohan.no_principal` in the second, and no `Stack` method runs
