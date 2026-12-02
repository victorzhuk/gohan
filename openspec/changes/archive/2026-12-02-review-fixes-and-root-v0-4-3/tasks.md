# Tasks

- [x] 1. Implement and verify B1: retry-safe subject erasure and grant pruning.
  Landed in `f610078` (`fix(core): make subject erasure retry-safe and complete`).
- [x] 2. Implement and verify B2: session control, takeover ordering, and store scopes.
  Landed in `444031b` (`fix(core): refuse takeover before any effect`).
- [x] 3. Implement and verify B3: skill resource bounds, streaming hashes, and pin checks.
  Landed in `17d2afc` (`fix(skills): cap served resources and stream hashes`).
- [x] 4. Implement and verify B4: provider bounds, usage estimates, redirects, and root pins.
  Landed in `6255599` (`fix(openai,anthropic): bound streamed tool arguments`).
- [x] 5. Implement and verify B5: E2B and Docker egress enforcement.
  Landed in `dfba30a` (`fix(e2b,docker): enforce egress across address families`).
- [x] 6. Implement and verify B6: ADK-Go, AG-UI, Eino, CEL, and MCP contracts.
  Landed in `4de5a80` (`fix(adkgo,agui,cel,eino,mcp): close runtime adapter gaps`).
- [x] 7. Implement and verify B7: API baselines, CI attempts, and release deadlines.
  Landed in `07c488b` (`build(ci): select the stable baseline before the candidate`).
- [x] 8. Implement and verify B8: specs, scenario registry, ADRs, and changelog.
  Landed in `ef0c4b0` (ADRs), `8b1e1c1` (capability specs, scenario registry, types index), and `c174978` (`CHANGELOG.md` `v0.4.3`).
- [x] 9. Pass the integration floor and final-tree public API regressions.
  At `f355fb8`, `task lint`, `task test`, `task tools:test`, `task api:check` (root compared against `v0.4.2`), and `task spec` with disposable live engines all exited 0.
- [x] 10. Pass exact-SHA PR and master CI.
  [PR #6](https://github.com/victorzhuk/gohan/pull/6) passed [PR CI](https://github.com/victorzhuk/gohan/actions/runs/46742800599) and [Performance](https://github.com/victorzhuk/gohan/actions/runs/46742800795), and exact-SHA [master push CI](https://github.com/victorzhuk/gohan/actions/runs/46744908897) passed all required jobs (`lint`, `spec`, `test`, `security`, `api-check`, `release-verify`) at `f355fb8`.
- [x] 11. Publish root `v0.4.3` and verify the public proxy and fresh consumer.
  Signed tag [`v0.4.3`](https://github.com/victorzhuk/gohan/releases/tag/v0.4.3) peels to `f355fb8`, [release workflow](https://github.com/victorzhuk/gohan/actions/runs/46833541519) passed, the public release is marked Latest, and a fresh `proxy.golang.org` consumer built all root packages and ran the quickstart. [Release evidence](../../../../docs/design/review-2026-11-30-final-grill-findings.md#release-evidence).
- [x] 12. Publish and verify the eight adapter patches and their fresh consumers.
  All eight signed `v0.1.1` tags (`adkgo`, `agui`, `anthropic`, `cel`, `docker`, `eino`, `mcp`, `openai`) peel to `f355fb8`, all eight release workflows and fresh public proxy consumers passed without replacements, root `v0.4.3` remains Latest, and PostgreSQL and E2B remain untagged. [Consumer evidence](../../../../docs/design/review-2026-11-30-final-grill-findings.md#release-evidence).
- [x] 13. Commit publication evidence and verify master CI.
  Landed in `71b12d2` (`docs(release): record v0.4.3 and adapter v0.1.1 publication evidence`); [master push CI](https://github.com/victorzhuk/gohan/actions/runs/46916477936) passed.
- [x] 14. Archive both changes, verify final master CI, and clean up release fixtures.
  `final-grill-and-root-v0-4-2` archived in `2f0752b` ([master push CI](https://github.com/victorzhuk/gohan/actions/runs/46916774780) passed). The archive push triggers [master CI](https://github.com/victorzhuk/gohan/actions/workflows/ci.yml?query=branch%3Amaster+event%3Apush). Verify that run by archive commit SHA and verify fixture cleanup separately.
