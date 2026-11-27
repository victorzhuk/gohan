# Design

## Entry documents

Replace the architecture construction example with a link to `examples/quickstart/main.go`. State the root Go 1.27.1 and stdlib-only baseline. Correct architecture's `§6.0` link. In overview principle 11, state one history write for no tools or read-only tools, two for idempotent or side-effect tools, plus retry appends.

Complete the architecture package map, including public graph helpers and the omitted standard, internal, tooling and example packages. A selective map does not make unlisted importable packages private. Packet 33 owns resume and lease-probe language. Packet 34 owns the budget cutover. Verify their integrated architecture rather than repeating those edits.

## Release documents

Use ADR-0173 as dated 2026-11-10 publication evidence, separate from later evidence. Keep retired local tags and the old transcript under historical headings. Report adapter status with `task adapters:verify -- -list`, manifest pins from each `go.mod`, and verifier-required root identities as separate facts. HTTP API's manifest currently requires `v0.3.0`, while the verifier expects `v0.4.0` and marks it pending. Do not call the latter released without isolated published evidence. Refresh these facts at apply time. Describe the pinned adk-go v2 adapter and shipped `FallbackReplay`; retain v1.7.0 only as dated evidence.

## Glossary and commands

Use `Taskfile.yml` as the command inventory in `AGENTS.md`, `README.md` and `docs/design/testing.md`. `spec:coverage` and `spec:gate` span nineteen workspace legs. `task spec` includes `spec:ledger`. `test:full` runs PostgreSQL, Redis and root only. In `CONTEXT.md`, one subtest uses the exact scenario ID by default. Approved multi-owner entries in `openspec/scenario_bindings.json` enumerate the packages and test paths that may also carry it.

## Tracked files

Remove tracked `yield` and `docs/gohan-spec.md` when applying this packet. Keep the archived monolith. Update `std/tool/exec/output.go` and other live links only where their destinations are broken. Packet 32 owns removal of `core/resume_validation.go`; verify its result and retain the test. Historical references to the superseded monolith and retained test are valid when their context remains clear.

## Verification

Search live links and check their destinations. Do not reject valid historical references merely because they mention the superseded monolith or retained test. Verify packet 35's gate default and Taskfile changes instead of repeating them. Run targeted documentation and link checks at application time. Preserve existing scenario bindings. Close only after required gates pass.
