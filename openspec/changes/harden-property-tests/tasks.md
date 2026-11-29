# Tasks

Run a failing regression before each production fix, then repeat it on the fix. Bound processes and Go workers. Run 2.1 before 2.2, and serialize 2.5 and 2.6 because they share `core/flowdef/flowdef.go`.

## 2. Shipped fixes

- [x] 2.1 Bound decimal expansion in `core/types/exact_json.go` before `big.Rat`. Count mantissa digits and exponent digits by magnitude without signed overflow, using `strconv.Atoi` for the exponent. Refuse above 4096 with `number_range`. Verify `TestCanonicalJSONRefusesLongNumbers` covers both exponent signs, nested values, oversized integers and the accepted boundary.
- [x] 2.2 Give failed argument canonicalization a raw SHA-256 fingerprint in `core/tool_fingerprint.go`, without field selection. Verify `TestToolFingerprintUncanonicalizableArgsStayDistinct` after 2.1.
- [x] 2.3 Stable-sort taint reports by argument path in `std/taint/taint.go`. Run `TestEvaluateReportSortedByArgument` with `-count=30`.
- [x] 2.4 Resolve fractions and exponent forms via the JSON number grammar in `yamlmini.Decode` and classify `json.Number` as a number in `rootKind`. Verify scalar rows and `TestParseYAMLDocNumbersAreJSONNumbers` against ADR-0223.
- [x] 2.5 Preserve exact doc numbers with `UseNumber` in `core/flowdef` and reject trailing input. Verify `TestCanonicalJSONKeepsDocNumbersVerbatim` for large integers, exponents and sorted keys.
- [x] 2.6 Document the limits of `DecodeJSON` and the auth and disclosure boundary of `ExplainHandler`. Verify the comments against the implementations.

## 3. Properties and deterministic pins

- [x] 3.1 Fix the message generator enum range. Add escaped control characters and normalized float zeros. Pin observed `Meta` numeric and nil-block behavior in `message_test.go` and record the result.
- [x] 3.2 Restrict manifest enums and add `TestManifestDriftProperty`. Verify baseline acceptance and typed drift naming the one mutated tool for description, effect, scope or trust changes.
- [x] 3.3 Remove the retrying frontend string generator and add finite floats to generated docs. Render matching JSON numeric literals verbatim. Verify `TestFrontendCanonicalStableProperty` checks decoded equality and canonical bytes.
- [x] 3.4 Rename `yamlmini`'s property file and replace retry loops with composed word generators. Assert `json.Number` syntax and non-integer forms, then run the package properties.
- [x] 3.5 Add `TestCanonicalJSONValueCanonicalFormProperty` with equivalent decimal spellings, object permutations, a fixed-point check and independent string arithmetic.
- [x] 3.6 Add `TestToolFingerprintFieldSelectionProperty` with permutation, selected and unselected mutations, and tool-name separation.
- [x] 3.7 Pin `textTokens("αaaa") == 3` and `textTokens("αaaaaaa") == 2` in `TestTextTokensDocumentedThreshold`.
- [x] 3.8 Verify `TestParseYAMLQuotedHashAndEscapedQuoteInSequence` preserves `a # b` and `escaped "quote": ok` inside a sequence doc.

## 4. CI and release notes

- [x] 4.1 Add `task test:properties` with 1000 default draws, `-count=1`, `-timeout 10m`, `-p 2`, `-parallel 2` and `-run 'Property$'`. Verify the task and a verbose positive control with 16 properties.
- [ ] 4.2 Run `task test:properties` after `task test:race` in the CI test job with a 15-minute step deadline. Verify the run in the release PR.
- [x] 4.3 Document test-local generators and deep-sweep CI in `docs/design/testing.md`. Verify the convention matches depguard and the CI task.
- [x] 4.4 Record five fixes, the YAML breaking change and the deep sweep under root `[Unreleased]`. Verify the entries match the shipped behavior.

## 5. Root v0.4.1

- [ ] 5.1 Prepare the signed release commit. Update README install, migration links and release state. Correct the v0.4.0 publication text and Go floor migration in the changelog. Verify version, date and link consistency.
- [ ] 5.2 Run the local floor with CPython 3.12, Docker and disposable live engines: `task build`, `lint`, `test`, `test:race`, `test:full`, `security:scan`, `api:check`, `test:properties`, `tools:test`, `adapters:verify` and `spec`. Inspect API diffs, baseline-equivalent adapter skips and the unchanged types index. Stop the live engines.
- [ ] 5.3 Open the release PR. Verify six required `ci.yml` jobs and PR performance on the exact SHA. Fast-forward master and verify the six master jobs on that SHA.
- [ ] 5.4 Verify signed clean master and absent local/remote tag and GitHub Release. Push annotated `v0.4.1` once. Verify the peeled origin SHA and successful release `verify` and `publish` jobs.
- [ ] 5.5 Verify public proxy origin within 30 minutes. In a fresh disposable module with only the public proxy, verify h1 sums, `v0.4.1 <nil>`, all root package builds and `Hello, quickstart!`. Record the evidence before adapter qualification.

## Workflow follow-up

- Validate and archive after both release changes complete.
