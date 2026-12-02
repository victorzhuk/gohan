# Tasks

- [x] 2. Fix and verify the core driver, grant erasure, input caps, release gates, PostgreSQL control, Docker policy, ADK flow, and Eino history.
  The fixes landed in `1cfbc06`, `a5bf89f`, `edd8308`, `2364ec4`, `952021a`, `8f6eb24`, `4e5b242`, and `4510d5f`. [Candidate CI](https://github.com/victorzhuk/gohan/actions/runs/46494784417) passed at `f032459`.
- [x] 3. Fix and verify E2B egress, CEL deadlines, OpenAI redirects, MCP numbers, AG-UI writes, and deferred scenario tracking.
  The fixes landed in `e106da2`, `53dc34a`, `3d5444a`, `b6f7236`, `e34412d`, and `cacf851`. [Candidate CI](https://github.com/victorzhuk/gohan/actions/runs/46494784417) passed at `f032459`.
- [x] 4. Record the review findings, reconcile the backlog, and regenerate the types index and scenario ledger.
  `e93e154` records the findings and backlog. At `v0.4.2`, `task spec:types spec:ledger` passed with a clean generated diff.
- [x] 5. Cut the root and integration changelog. Verify root tag validation and release notes.
  At `f032459`, tag validation returned `root`. All 1,626 bytes of the extracted notes matched the [published release](https://github.com/victorzhuk/gohan/releases/tag/v0.4.2).
- [x] 6. Pass the local release floor, including the live M4 spec gate.
  The candidate passed lint, tooling, short, race, property and full tests, API checks and the live M4 gate. On December 1 the tagged tree also passed the build, security scan, eligible adapter checks, example tests, all 12 example runs and the standalone quickstart. [Release evidence](../../../../docs/design/review-2026-11-30-final-grill-findings.md#release-evidence).
- [x] 7. Pass candidate PR checks, fast-forward master, and verify push CI on the exact candidate commit.
  [PR #5](https://github.com/victorzhuk/gohan/pull/5) and [master push CI](https://github.com/victorzhuk/gohan/actions/runs/46496545608) passed at `f032459`.
- [x] 8. Publish the root and eight adapter patch releases. Verify every tag and release.
  Root [`v0.4.2`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.2) published at `f032459`. All eight signed `v0.1.1` adapter tags peel to `f355fb8` locally and on origin. Both release jobs passed for each tag, and all eight published releases matched their notes. Root [`v0.4.3`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.3) remains Latest.
- [x] 9. Build fresh public Go proxy consumers for the root and all eight adapters.
  Nine fresh consumers verified the versions at `f355fb8` and built without replacements or direct fallback. Root `v0.4.3` ran the quickstart. Anthropic and OpenAI selected root `v0.4.2`; the other six adapters selected `v0.4.1`. [Consumer evidence](../../../../docs/design/review-2026-11-30-final-grill-findings.md#release-evidence).
- [x] 10. Commit publication evidence and push it to master.
- [x] 11. Validate and archive the change. Record the archive in the implementation order.
