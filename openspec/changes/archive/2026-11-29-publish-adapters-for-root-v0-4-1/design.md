# Design

## Context

See [proposal](proposal.md). `task adapters:verify -- -list` reports four eligible, twelve pending and one blocked module at the baseline. Eligibility, a passing conformance run and a published module are separate facts.

## Goals / Non-Goals

**Goals:** Qualify each unblocked adapter as a standalone module and retain checkable evidence for the version consumers can install.

**Non-Goals:** Publish examples, add live E2B credentials, or change root behavior to accommodate an adapter.

## Decisions

- Re-pin with `GOWORK=off` and no replacement. Build, vet and run the verifier witness on the published dependency. Run daemon-backed adapters serially.
- The verifier refuses explicit pending subjects. Trial the candidate pin and eligible status together in an isolated checkout. Persist inventory changes only for passing trials. Keep one owner for production inventory edits.
- Give verifier tests a fixture-owned status map through `runIn`; do not make acceptance depend on production inventory. Keep the wrong-pin and pending refusal checks.
- Use the Docker fixture relative to its package directory and provision it in hosted release verification. Isolated module copies cannot assume a `go.work` ancestor.
- Use separate annotated adapter tags on the same verified master SHA. Treat a published release, the proxy origin, and a clean consumer build as separate gates. Document publication only after it is observed.

## Risks / Trade-offs

- An adapter may need an unavailable witness or a root change. Keep it pending, record the exact blocker, and continue other adapters without tagging it.
- A local witness can pass while hosted CI fails. Revert that candidate's inventory admission and rerun the affected verification before tagging others.
- Fixture provisioning consumes CI time. Use the bounded adapter verification deadline and provision the same inputs as the spec job.

## Migration Plan

After the root consumer proof succeeds, qualify and commit one adapter at a time. Verify the local floor and exact hosted revisions before tags. If an individual publication job fails, resume on the same tag. Add the dated publication evidence and install commands after the public checks.
