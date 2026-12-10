# Proposal

## Why

Release documentation has drifted from the published state. The README installs and links root `v0.4.4` while `v0.4.5` is tagged and its release-note links stop at `v0.4.3`. `docs/design/architecture.md` names `v0.4.3` as the published root, and `docs/design/compatibility.md` ends its publication history on 2026-12-02. The capability-freeze wording in `AGENTS.md`, `docs/overview.md` and `docs/design/architecture.md` §4.2a cites M0 although M4 is closed. `adapter/openai` carries two unreleased fixes past `adapter/openai/v0.1.1` (0017a98, 280eed7) and the integrated `repair-openai-stream-wire` repair.

## What Changes

- Point the README install and root-release references at the confirmed latest published root and add the `v0.4.4` and `v0.4.5` release-note links, checking each fragment against its release heading.
- Update the published-root line in `docs/design/architecture.md` and extend the `docs/design/compatibility.md` publication history after confirming the GitHub release, peeled tag and module-proxy entry for each version.
- Restate the capability freeze in `AGENTS.md`, `docs/overview.md` and `docs/design/architecture.md` §4.2a without the retired M0 milestone, citing the ADR-0098 freeze as expired at M4 (ADR-0244).
- Verify the publication candidate contains the integrated OpenAI wire repair and both historical fixes, prove the tagged fix evidence and exact-commit release gates, publish any missing fix, and update every current root-pin statement in the README, compatibility and architecture prose.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

None. Documentation and one adapter patch release only.

## Impact

No spec delta. The standing-rule wording records the ADR-0098 supersession as an open integration gate; this change creates no ADR. The stale `Stack.Maintain` reference in `core/stores/retention.go:84` is owned by `repair-long-lived-retention` and only cross-referenced here, not a gate. Publication facts are re-confirmed at apply time before they are written.