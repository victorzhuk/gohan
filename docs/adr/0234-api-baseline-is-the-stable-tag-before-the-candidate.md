# ADR-0234: API baseline is the stable tag before the candidate

Status: accepted · Origin: v0.4.2 final review (2026-11-30)

## Decision

`task api:check` compares each module with its newest stable tag reachable from HEAD that does not peel to HEAD. `tools/release api-baseline` selects it. A missing baseline skips the module with a note. The task fails when it compares no module. A release fails when its module has an earlier stable tag but no baseline. A first release is the exception.

## Consequences

The candidate cannot compare against itself or a future tag. Stable-version grammar lives in `tools/release`. `tools/apicheck` retains `-tag` and `-dump-ports`.
