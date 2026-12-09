# ADR-0248: Requirement text normalization across capability specs

Status: proposed

## Decision

Seventeen requirements across twelve capability specs carried paragraphs over 500 characters, failing `openspec validate --specs --strict` at the 2026-12-03 baseline (24 of 36 passing). Each flagged paragraph is normalized by one of two methods, with no normative content added, dropped or weakened:

- **Split**: a paragraph stating several behaviors becomes separate `### Requirement:` blocks, each stating one behavior. Every existing scenario block follows the requirement that states its behavior.
- **Move**: example and edge-case detail of a single behavior folds into that requirement's existing scenario rows as WHEN/THEN pairs.

Every scenario ID stays byte-identical; no scenario block is created or removed. Requirement names change only where a split needs them.

Affected specs and results: agui (1 split), interop (1 split), languages (2 splits), limits (1 split), model (1 split), recovery (1 move), runtime (1 split, 1 move), sandbox (1 split, 1 move), skills (1 split), stores (2 splits, 1 deduplication), subflows (1 split), telemetry (1 relocation plus split). `openspec validate --specs --strict` passes 36 of 36.

Two judgment calls:

- stores `Postgres session run discovery` drops one sentence that duplicated `A failed lease probe refuses` verbatim; the surviving requirement and its three scenarios keep the signature wording and the refusal rules.
- telemetry `Telemetry conventions and prompts` relocates its feedback-recording paragraph into the `Telemetry` requirement and gives the prompt rules their own blocks; `telemetry.replay-strictness` moves under `Prompt source contract`, where its behavior is stated.

The strict validator warns when a requirement owns no scenario, so each resulting requirement keeps at least one existing scenario.

## Consequences

`task spec:types` regenerates `docs/design/types.md` with the new requirement names. The scenario registry is untouched: no row gains, loses or changes an ID, so scenario bindings and the M4 gate are unaffected. A change delta that later MODIFIED a renamed requirement would need its block retitled at sync; no active delta modifies any normalized requirement (verified against `openspec/changes/` on 2026-12-03). Normalization changes no behavior, so no test moves with it.
