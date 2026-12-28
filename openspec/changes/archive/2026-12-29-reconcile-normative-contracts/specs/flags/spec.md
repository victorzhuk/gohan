## ADDED Requirements

### Requirement: Unfenced Flags port and FlagSnapshot type parity

`Flags` MUST be declared outside any `(illustrative)` code fence so `task spec:types` verifies its method set. `FlagSnapshot` MUST match `runtime.FlagSnapshot` (`map[string]any`).

#### Scenario: FlagSnapshot matches runtime carrier
ID: `flags.snapshot-type-parity`
- **WHEN** `task spec:types` checks `openspec/specs/flags/spec.md` against `core/runtime/runtime.go`
- **THEN** `Flags` matches its shipped method set and `FlagSnapshot` is `map[string]any`
