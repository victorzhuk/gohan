## 1. Pin

- [x] 1.1 Raise `adapter/eino` to eino v0.9.23 and fix any API breaks. Evidence: `go build ./...` and `go test -short ./...` pass in the adapter module, recorded with the revision, the commands, the exact resolved version and the result. The 2026-12-03 scratch pass against v0.9.23 is feasibility evidence only and is not acceptance evidence.
- [x] 1.2 Update the note naming v0.9.1 in `docs/design/adapters.md`.
- [x] 1.3 Verify the candidate with `GOWORK=off`: confirm Eino `v0.9.23` and root `v0.4.6` without replacements, then require clean module manifests and a passing `TestConformance` in the isolated release witness.

## 2. Foreign model bridge

- [x] 2.1 Implement `NewForeignModel` with message conversion at the `*schema.Message` model boundary (system role, history, block order, tool-call IDs), per-call tool binding including the empty set, indexed stream folding with complete `ToolUse` blocks, one final-chunk usage record with the estimated fallback, the declared request-surface refusals and the documented error mapping. Bind `runtime.eino-foreign-model-roundtrip`, `runtime.eino-foreign-model-stream`, `runtime.eino-foreign-model-usage-estimate`, `runtime.eino-foreign-model-stream-teardown`, `runtime.eino-foreign-model-error-class`, `runtime.eino-foreign-model-tool-binding`, `runtime.eino-foreign-model-surface` and `runtime.eino-foreign-model-governed-chain`.
- [x] 2.2 Verify construction for both tenant-key modes and the default platform mode without a configured `ProviderKeySource` under `runtime.eino-foreign-model-key-mode`, with `model.foreign-model-no-key-lookup` and `model.foreign-model-tenant-mode-rejected` as the model-contract witnesses.
- [x] 2.3 Re-run the adapter conformance legs (`conformance.Runtime`, message fidelity, einoflow suites) and the module short suite against the new pin.

## 3. Spec and release

- [ ] 3.1 Publish the Eino patch after isolated verification, a compatible API comparison against `adapter/eino/v0.1.1`, and green CI at the candidate commit. The scenario registry, generated types index and CHANGELOG entries are in place. The stream cancellation precondition and its teardown scenario follow [ADR-0250](../../../../docs/adr/0250-eino-foreign-model-cancellation.md). Close this task after a fresh public Go proxy consumer builds the published adapter without replacements.

## Evidence

Revision: `2243cb2` plus the working tree of this change (uncommitted at record time). All commands ran in `adapter/eino` unless noted.

- 1.1: `go get github.com/cloudwego/eino@v0.9.23 && go mod tidy`; `go list -m github.com/cloudwego/eino` -> `v0.9.23`, no workspace replacement; `go build ./...` exit 0; `go test -short -p 4 -timeout 240s ./...` -> ok `adapter/eino`, ok `adapter/eino/einoflow` (156 pass); `go mod tidy -diff` clean; `golangci-lint run ./...` 0 issues. No API breaks from the pin move.
- 1.2: `docs/design/adapters.md:19` names eino v0.9.23.
- 2.1/2.2: `go test -short -p 4 -parallel 4 -timeout 200s -count=1 -run TestForeignModel -v .` (driver run on the final tree) -> 11/11 scenario subtests PASS (exact IDs as listed in 2.1/2.2). Two review fix rounds landed: ToolChoice maps auto/none/any onto `model.WithToolChoice` (eino v0.9.23 carries it), tool `Schema` rides `ParamsOneOf`, clean-EOF close witnessed; then nil-Index standalone folding, atomic tool names and `{}` for parameterless calls per eino v0.9.23 `concatToolCalls`, terminal-yield exhaustion assertions on all three error paths, recv-error close witness, and the strengthened usage/stream/surface/tool-binding cases. Coder final runs: module short suite 161 pass, `golangci-lint run ./...` 0 issues, `-race -run TestForeignModel` 30 pass no race.
- 2.3: `go test -short -run 'TestConformance|Fidelity' -v .` -> `TestConformance` PASS (`runtime.conformance-eino`), `TestMessageFidelity` PASS, `TestRuntimeHistoryFidelity` incl. `messages.eino-runtime-carries-system-role`; `go test -short ./einoflow` ok.
- 3.1 partial: 11 registry rows origin `bump-eino-adapter`; main-spec sync verbatim (independent acceptance review); `task spec:types` clean (dups/undefined/drift empty); `task spec:ledger` exit 0 after overview regeneration; `openspec validate bump-eino-adapter --type change --strict --no-interactive` valid; `go run ./tools/apicheck -dir adapter/eino -tag adapter/eino/v0.1.1` on the final tree -> exported API compatible. Full `task api:check` fails on `adapter/anthropic` (`types.IsGovernedModelOptionKey` undefined against its pinned published root) — pre-existing root-publication drift, no anthropic file in this change.
- 1.3: The initial isolated build failed against root `v0.4.1`, which lacked the run-limit APIs used by the adapter tests. With published root `v0.4.6`, `GOWORK=off go -C adapter/eino list -mod=readonly -m -json` confirmed the root and Eino `v0.9.23` without replacements. `go run ./tools/release witness --tag adapter/eino/v0.1.2` passed `TestConformance` and `TestForeignModel` and printed the exact `adapter/eino PASS` subject. The release API baseline selected `adapter/eino/v0.1.1`, and the comparison reported the Eino API compatible.
