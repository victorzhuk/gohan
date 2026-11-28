# Design

## Dependency scope

ADR-0222 pins `pgregory.net/rapid` v1.3.0 for tests in the root module. Depguard denies production imports. The standard library still supplies the fuzz runner, and adapter modules gain no test dependency of their own. Ephyra requires a Rust harness and does not provide a Go dependency.

## Conventions

See `docs/design/testing.md` §11. One serial `rapid.Check` per property, no subtests, and generators beside the property. Prefer the cheapest oracle that can detect the failure. Expand generated inputs after a clean run. Keep replay files local and turn a shrunk counterexample into a deterministic regression. Random seeds are the default.

## Seed properties

| Test | Oracle | Residual risk |
|---|---|---|
| `TestMessageJSONRoundTripProperty` | Exact persisted JSON round trip | Unseen combinations of message blocks corrupt history or checkpoints. |
| `TestDecodeJSONArbitraryInputProperty` | No panic, zero definition on error | Malformed flow JSON crashes the harness or leaks a partial definition. |
| `TestParseArbitraryInputProperty` | Source line and entry shape, or a line-tagged error | User-authored front matter panics or cites the wrong source line. |
| `TestDecodeArbitraryInputProperty` | Supported node shapes and depth, or a line-tagged error | Malformed nested YAML panics or escapes the parser's value contract. |
| `TestParseRenderRoundTripProperty` | Independently rendered entries decode to the model, including physical line offsets | Block lists shift the positions of subsequent entries. |
| `TestFrontendParseArbitraryInputProperty` | No panic, zero definition on error | Malformed front-end input escapes error handling. |
| `TestFrontendJSONAndYAMLAgreeProperty` | Both parses equal one generated definition | Equivalent documents produce different step shapes or schema bytes. |
| `TestFrontendLayoutInvariantProperty` | Comments, blank lines and a common indent offset preserve the definition | Layout-only changes alter flow behavior. |
| `TestStatePatchApplyProperty` | Independent patch reader produces the exact decoded next value | Clients retain stale members or the wrong state shape. |
| `TestManifestRoundTripProperty` | Decoded manifest equals the source name-to-hash map | Entries disappear or hashes change during persistence. |
| `TestManifestOrderIndependentProperty` | Original, reversed and sorted input produce equal bytes | Tool registration order changes a pinned file. |
| `TestHeuristicMonotonicInASCIITextProperty` | Appending ASCII to ASCII-only text never decreases the estimate | An extended ASCII request slips under a budget its prefix would fail. |

The message generator uses persisted values: no provider-only blob fields or arbitrary Go values in JSON slots. Nil blocks, byte slices and metadata maps normalize on the wire and are not drawn for exact equality. The YAML entry oracle matches the key against its source line. Flow generation covers all ten step kinds, constrains schema map keys to YAML's unquoted key grammar, and uses canonical JSON for raw schema payloads. Manifest generators draw unique tool names because duplicate registrations are last-write-wins in the pin map.

## Findings and fixes

- **F1, patch shape transitions.** Object-to-non-object and array/scalar-to-object transitions now replace the value at its path. Null-to-empty-object replaces as well: no member add can create an empty target. The existing null-to-nonempty-object convention stays: the independent reader materializes a null parent only when applying a member add. It compares results exactly, so null and an empty object are never interchangeable in the oracle.
- **F2, token estimate documentation.** Appending ASCII to mixed text can cross the quarter-non-ASCII threshold and switch from `bytes/2` to `bytes/4`. For example, `αaaa` counts 3 and `αaaaaaa` counts 2 before framing. The comment now limits monotonicity to ASCII-only text. The formula is unchanged.
- **F3, quoted hashes in YAML sequence mappings.** A generated definition exposed truncation of `"a # b"` in a sequence item's first mapping value. The decoder now takes the value from the original line and strips comments with quote context. A deterministic decoder case covers the fix. The generator retains `#`.
- **F4, escaped quotes in YAML sequence scalars.** The race sweep generated a scalar containing an escaped double quote before a colon. The delimiter scanner mistook the colon for a mapping separator. It now skips escaped bytes within double quotes. The decoder regression and both stored front-end counterexamples pass with the full generator alphabet.

## Verification

- Inject a production rapid import. Depguard must report exactly one `rapid is test-only` finding. Remove the control.
- Run a deliberately failing rapid property twice with `-count=1`. Confirm the first invocation writes an ignored fail file and the second replays that same path. Remove the control and its replay file.
- Confirm the patch, quoted-hash and escaped-quote regressions fail before their fixes and pass afterward.
- Run the seven affected packages under `go test -short -timeout 2m -p 2 -parallel 2`, then `go test -race -timeout 5m -p 2 -parallel 2`.
- Repeat all seven packages once with `RAPID_CHECKS=2000 go test -count=1 -timeout 5m -p 2 -parallel 2`.
- Run `FuzzParse` and `FuzzDecode` separately for 20 seconds each with `-parallel 2`. Check that neither produces a crash corpus.
- Pipe root `go test -json -short` output through `tools/spec_coverage.py` and require `unregistered=0`.
- Run short tests for `./core/...` and `adapter/agui` as patch-consumer regression checks.
- Run `task lint`, `task test`, `task spec`, and `openspec validate add-rapid-property-testing`. If live-engine prerequisites fail, report the unexecuted legs separately from root scenario neutrality.
