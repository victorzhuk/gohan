# Tasks

## 1. Contracts and decisions

- [x] 1.1 Apply the model and identity spec deltas. Register each new scenario once and bind it to one test owner.
- [x] 1.1a Bind `model.openai-*` IDs in `adapter/openai` and `model.anthropic-*` IDs in `adapter/anthropic`. Bind `identity.http-auth-infrastructure-error` in `adapter/httpapi`. Keep the existing `identity.http-authenticator-required` binding there.
- [x] 1.2 Record the attachment, priority and authentication decisions in an ADR. Document the priority profile setting and compatibility impact.

## 2. Provider fidelity

- [x] 2.1 Refuse unresolved OpenAI image, audio and file blocks and Anthropic image and file blocks with `ClassPermanent` before transport. Preserve Anthropic audio classification. Test refusal and successful data and provider-ID mappings.
- [x] 2.2 Implement opt-in OpenAI priority encoding. Reject an unset field and collisions with adapter-owned fields or `Extra` before transport. Test the raw body and absence of transport on each refusal.
- [x] 2.3 Preserve Anthropic drop telemetry and OpenAI drop logging. Add OpenAI count telemetry using an available seam. Test both adapters with six breaks, cap four, four markers and two drops. Test no-drop behavior.

## 3. HTTP boundary

- [x] 3.1 Map explicitly classified authenticator infrastructure errors to a fixed 503. Keep unclassified errors and invalid principals at 401. Test both responses and absence of stack calls.
- [x] 3.2 Preserve fail-closed `randHex` and `synthKey` paths. Test controlled entropy failures without exposing a new public injection seam.

## 4. Closure

- [x] 4.1 Run targeted OpenAI, Anthropic and HTTP adapter tests. Run `task api:check` for the profile change. Confirm each new scenario has one binding owner.
- [x] 4.1b Verify adapter dependencies outside `go.work`. If the priority setting or authentication error marker requires a newer root, record affected adapters as pending until their pins resolve to a published compatible version and isolated conformance passes. A workspace pass is not release evidence.
  - Evidence: `GOWORK=off go build -mod=readonly ./...` passes in `adapter/openai` and `adapter/anthropic` against root `v0.2.0`; the priority setting is adapter-local (`openai.Config.PriorityField`) and the auth marker is `adapter/httpapi.ErrAuthUnavailable`, so neither requires a newer root. `adapter/httpapi` isolated build is pending on its existing `go.sum` gap (no entry for root `v0.3.0`), which predates this change and is already reported pending by `task adapters:verify`; workspace tests are not release evidence for it.
- [x] 4.2 Update the changelog. Run `task lint`, `task spec` and `task test`. Keep this task open until all gates pass.
