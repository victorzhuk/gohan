# Tasks

## 1. Contracts and decisions

- [x] 1.1 Apply the taint, AG-UI and suspension spec deltas. Register each new scenario once and bind it to one test owner.
- [x] 1.1a Bind all `taint.per-request-tools-*` IDs in `core`. Bind `agui.host-authentication-boundary` and `agui.server-principal-scope` in `adapter/agui`. Bind `suspension.token-absent-from-store-errors` in `core/stores`. PostgreSQL tests remain separate without duplicating that ID.
- [x] 1.2 Record admission, host identity and token error decisions in an ADR. Update AG-UI package and operator documentation.

## 2. Admission and identity

- [x] 2.1 Reuse the build trifecta calculation for base-plus-request tools. Preserve the existing error type, provider-tool rule and build metric contract.
- [x] 2.2 Test refusal, policy admission and disabled-exfil admission. Exercise the AG-UI frontend option before admission.
- [x] 2.3 Document and test host authentication and authorization for SSE and WebSocket. State that `WithPrincipal` applies to the entire server instance.

## 3. Checkpoint errors and cursor compatibility

- [x] 3.1 Remove token material from all consume error chains in memory and PostgreSQL. Preserve sentinel matching. Test mismatched, consumed and expired paths for both stores.
- [x] 3.2 Preserve PostgreSQL snapshot IDs, cursor encoding and frozen membership. Test existing-format continuation, owner, filter and expiry checks, and untrusted ordinal behavior.

## 4. Closure

- [x] 4.1 Run targeted core, AG-UI and PostgreSQL tests. Run the PostgreSQL full-tag lane with its required infrastructure. Confirm each new scenario has one binding.
- [x] 4.2 Update the changelog. Run `task lint`, `task spec` and `task test`. Keep this task open until all gates pass.
