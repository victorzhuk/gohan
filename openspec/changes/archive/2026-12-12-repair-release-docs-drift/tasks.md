## 1. Release references

- [x] 1.1 Confirm the latest published root by matching the GitHub release, the peeled annotated tag (`git rev-parse <tag>^{}`) and the module-proxy metadata; record the three matching facts.
- [x] 1.2 Run the exact README install command for that root in a clean module against the public proxy only, with no direct fallback or replacement; record the result.
- [x] 1.3 Point the README install and root-release references at the confirmed root and add the `v0.4.4` and `v0.4.5` release-note links, checking each `#fragment` against its `CHANGELOG.md` heading and labelling them release notes unless migration instructions exist.
- [x] 1.4 Update the published-root line in `docs/design/architecture.md` release rules to the same confirmed version.
- [x] 1.5 Extend the `docs/design/compatibility.md` publication history with dated evidence for `v0.4.4` and `v0.4.5` after confirming the GitHub releases and module-proxy entries.
- [x] 1.6 Add the changelog entry under [Unreleased].

## 2. Capability freeze wording

- [x] 2.1 Record the ADR-0098 freeze resolution before writing the standing rule: ADR-0098 reads "New capability specs are frozen until M0 ships; candidates go to `docs/backlog.md`"; the freeze is restated without the retired M0 milestone: no new capability specs without an approved proposal; candidates go to `docs/backlog.md`. Do not edit ADR-0098 and create no ADR in this change.
- [x] 2.2 Restate the freeze in `AGENTS.md`, `docs/overview.md` and `docs/design/architecture.md` §4.2a without the retired M0 milestone: no new capability specs without an approved proposal; candidates go to `docs/backlog.md`.

## 3. OpenAI adapter patch release

- [x] 3.1 Verify the publication candidate contains the integrated `repair-openai-stream-wire` repair plus the streamed tool-call validation (0017a98) and rate-limit reset rejection (280eed7) fixes. Record tagged fix evidence and the successful release gates for that exact commit.
- [x] 3.2 If either historical fix or the integrated wire repair is unpublished, publish the next compatible adapter version against the required published root; prove it with a fresh public-proxy consumer build and record the evidence in the compatibility history.
- [x] 3.3 Reconcile every current OpenAI root-pin statement, not only adapter table cells: the README table and prose, `docs/design/compatibility.md` publication and verifier prose, and `docs/design/architecture.md` §5. Check the published adapter's required root pin and the checkout pin separately, and update current prose when either changes.

## 4. Verification

- [x] 4.1 Run documentation link checks including version-specific fragments and `task adapters:verify -- -list`; reconcile the edited tables with its output.
- [x] 4.2 Confirm the `core/stores/retention.go:84` `Stack.Maintain` reference is owned by `repair-long-lived-retention`; the retention repair is not an acceptance gate for this change.

## Apply evidence

- **1.1:** GitHub marks [root `v0.4.6`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.6) as latest, published 2026-12-10. The local annotated tag and the GitHub tag both peel to `e786f60c6d5ba11078af96b7670654fb7c456cd1`; the [public proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/@v/v0.4.6.info) reports the same tag and commit.
- **1.2:** `go get github.com/victorzhuk/gohan/core@v0.4.6` passed in a fresh module and module cache with `GOWORK=off` and `GOPROXY=https://proxy.golang.org`. `go list -m -json github.com/victorzhuk/gohan` reported `v0.4.6` with no replacement.
- **2.1:** [ADR-0244](../../../docs/adr/0244-embedding-port.md) records that the temporary ADR-0098 freeze ended with M4. [The implementation order](../IMPLEMENTATION_ORDER.md) records M4 as archived. The standing rule requires an approved proposal for a new capability spec and sends candidates to `docs/backlog.md`.
- **3.1:** The annotated [`adapter/openai/v0.1.2` tag](https://github.com/victorzhuk/gohan/releases/tag/adapter/openai/v0.1.2) peels to `7511eea6d9e93b21ddb00252eddf8d622de19002`. `git merge-base --is-ancestor` confirmed `0017a98`, `280eed7`, `029e0b0`, `3b654aa`, `9235a67` and `4e3d121` are all ancestors. `ci-gate` passed at that SHA: [the master push run](https://github.com/victorzhuk/gohan/actions/runs/48514413758) passed all six required jobs, and [the tag release workflow](https://github.com/victorzhuk/gohan/actions/runs/48516081117) verified and published the same commit.
- **3.2:** In a fresh module and module cache, `go get github.com/victorzhuk/gohan/adapter/openai@v0.1.2` and `go build github.com/victorzhuk/gohan/adapter/openai` passed with `GOWORK=off`, the public Go proxy only, and the public checksum database. `go list -m -json all` reported adapter `v0.1.2` and root `v0.4.6`, both without replacements. The [proxy metadata](https://proxy.golang.org/github.com/victorzhuk/gohan/adapter/openai/@v/v0.1.2.info) reports the same tagged commit.
- **3.3:** The published OpenAI adapter, checkout manifest and verifier pin root `v0.4.6`. The previous published `v0.1.1` independently built with root `v0.4.2` through the public proxy without direct fallback or replacements.
- **4.1:** The Pandoc-based check passed 52 local links, including all 10 version-specific changelog links. `task adapters:verify -- -list` passed and reported 15 eligible adapters, PostgreSQL pending and E2B blocked. The inventory agrees with the edited documentation. This check did not run conformance.
- **4.2:** Task 1.1 of [the retention repair](../repair-long-lived-retention/tasks.md) owns the former `Stack.Maintain` reference at `core/stores/retention.go:84`. That repair added the entry point; this change does not edit retention code or depend on its acceptance.