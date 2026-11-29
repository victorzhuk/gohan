# Tasks

## 6. Standalone adapter qualification

- [x] 6.1 Verify the public root v0.4.1 quickstart proof before changing adapter pins. Keep `e2b` blocked on its live credential and transport.
- [x] 6.2 Re-pin the 16 unblocked modules to root v0.4.1 with `GOWORK=off`. Tidy, build with `-p 2`, vet, fix module-local breaks and run `task adapters:verify -- -mod adapter/<name>` with the candidate inventory. Require `PASS` and no replacement. Run `docker`, `postgres` and `redis` serially.
- [x] 6.3 For each passing trial, set its expected root to `v0.4.1` and its status to eligible. Keep a single inventory owner. Verify and commit the adapter with its inventory change.
- [x] 6.4 For each adapter needing a root change or unavailable witness, retain pending status, restore the failed candidate's directory and record its exact blocker. Verify the withheld adapter has no new tag.

## 7. Verifier and hosted fixtures

- [x] 7.1 Remove `httpapiPendingTag` and give `runIn` an explicit status inventory. Keep fixtures independent of production maps. Verify default skips, explicit pending refusal, mixed outcomes, local-tag immunity, missing witnesses, wrong pins, blocked status and pin/reason maps with `go test -count=1 -timeout 2m -p 2 -parallel 2 ./tools/adapterverify`.
- [x] 7.2 Resolve `.apk-cache` relative to the Docker package and preserve the missing-index remediation hint. Verify the witness from the verifier's isolated module copy.
- [x] 7.3 Provision `APKINDEX.tar.gz` and `alpine:3.23` in CI `release-verify`. Set a 45-minute verifier deadline, 50-minute step timeout and 60-minute job timeout. Verify hosted adapter conformance.
- [x] 7.4 Provision the same fixture in release `verify` only for adapter tags. Verify adapter release logs show the fixture checks before the adapter witness.

## 8. Release and migration docs

- [x] 8.1 Reconcile README, architecture, compatibility, risks and testing docs with verified root versions and each adapter's pin, required root, status and published tag or hold reason. Correct the M2 port freeze and quickstart prerequisites. Verify the stale release wording search is clean except changelog history older than v0.4.0.
- [x] 8.2 Record adapter publication, behavior changes and the Docker fixture fix under `[Unreleased]`. Complete root v0.4.0 migrations for ledger, grants, private-read isolation, limits, provider errors and `ScopeUser`. Verify each published tag against release and proxy evidence before claiming publication.
- [x] 8.3 Verify the README early-development notice is unchanged.

## 9. Release gates and public consumer proof

- [x] 9.1 Repeat the root local release floor and adapter sweep. Require 16 passes and only the `e2b` skip unless a named contingency applies. Verify the PR and master CI on the exact final SHA. Restore failed hosted candidates to pending and repeat affected gates. The final sweep passed 15 adapters and skipped only PostgreSQL (hosted migration test timeout) and E2B (live access).
- [x] 9.2 Verify each tag and release is absent before tagging. Tag approved adapters at the verified master SHA as `adapter/<name>/v0.1.0`, except `otel` at `v0.1.1`. Push one ref per release run. Verify every peeled SHA. Do not tag examples.
- [x] 9.3 Verify each release's `verify` and `publish` jobs, published non-latest GitHub Release, and public proxy version list and origin hash.
- [x] 9.4 In a fresh module per published adapter, add a source file importing the adapter and a root package. Fetch its tag and root `v0.4.1` via the public proxy, tidy and build all adapter packages. Verify both versions and no replacement in `go list -m`.

## Workflow follow-up

- Validate and archive both changes. Record the root and adapter SHAs, release and CI links, consumer proofs, withhold reasons and five root defects fixed.
