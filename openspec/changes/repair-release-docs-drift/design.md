# Design

## Context

At authoring, `git tag` shows root `v0.4.5` (d7b645f, 2026-12-03) as the latest tag and `v0.4.4` (c45305f, 2026-12-03) before it, while the README names `v0.4.4` and links release notes only through `v0.4.3`. `CHANGELOG.md` carries `[0.4.4]` and `[0.4.5]` entries dated 2026-12-03; those entries are release notes, not migration sections. `docs/design/architecture.md` says the published root is `v0.4.3`, and its §4.2a still says new capabilities are frozen until M0 ships; `docs/design/compatibility.md` ends its evidence at the 2026-12-02 `v0.4.3` and `v0.1.1` adapter releases. `AGENTS.md` and `docs/overview.md` repeat the M0 freeze wording. `openspec/changes/IMPLEMENTATION_ORDER.md` records the M4 umbrella as archived, and ADR-0244 records that the ADR-0098 capability freeze ended with M4. `adapter/openai/v0.1.1..HEAD` holds exactly two adapter commits: 0017a98 (streamed tool-call and usage validation) and 280eed7 (rate-limit reset rejection); the integrated `repair-openai-stream-wire` change is a dependency of the publication candidate.

## Decisions

- Confirm the latest published root by matching three facts before writing it: `gh release view`, the peeled annotated tag (`git rev-parse <tag>^{}`) and the module-proxy metadata. Then run the exact command the README documents in a clean module against the public proxy only, with no direct fallback and no replacement, and record the result. If publication diverges from the tags, record what the evidence shows.
- Sync the README install, root-release references and release-note links, the architecture release rules and the compatibility publication history to the confirmed release. Check every version-specific link fragment against its rendered `CHANGELOG.md` heading and label the links as release notes unless migration instructions exist.
- Restate the freeze as a standing rule: no new capability specs without an approved proposal; candidates go to `docs/backlog.md`. Record the ADR-0098 temporary freeze as expired at M4 (ADR-0244) or land a superseding ADR; this change creates no ADR. Apply the wording to `AGENTS.md`, `docs/overview.md` and `docs/design/architecture.md` §4.2a.
- The publication candidate must include the integrated `repair-openai-stream-wire` repair plus 0017a98 and 280eed7. Prove the tag carries all three, and prove the release gates passed at that exact commit, before claiming the adapter fixed.
- Update every current OpenAI root-pin statement, not only the adapter table cells: README prose, `docs/design/compatibility.md` publication and verifier prose, and `docs/design/architecture.md` §5. Check the published adapter's required root pin and the checkout pin separately; update current prose when either changes.
- Do not touch `core/stores/retention.go:84`: `repair-long-lived-retention` adds the `Stack.Maintain` entry point the comment names. This change only confirms that ownership; the retention repair is not a release-docs acceptance gate.

## Open gates

- **ADR-0098 supersession.** Introducing the standing rule requires recording ADR-0098's temporary freeze as expired with the M4-closed evidence (ADR-0244, `IMPLEMENTATION_ORDER` M4 archived) or landing a superseding ADR. This change creates no ADR; the gate must close before task 2.2 writes the wording.
- **Integrated OpenAI publication.** At authoring the public module proxy lists only `adapter/openai/v0.1.0` and `v0.1.1`, so an integrated wire-repair release is pending. Confirm the tag and exact-commit release gates before claiming the fix; do not invent a version.
- **Exact README install.** The fresh proxy-only consumer install of the documented root remains unverified at authoring; task 1.2 supplies the evidence.

## Verification

Run documentation link checks over the edited files, including version-specific fragments. Run `task adapters:verify -- -list` and reconcile the README, compatibility and architecture tables with its output. Run the fresh proxy-only consumer build for the confirmed adapter version and record tagged fix evidence, successful exact-commit release gates and the consumer build in the compatibility history.