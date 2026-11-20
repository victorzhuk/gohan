# ADR-0206: Four spec corrections recorded from the post-M4 review

Date: 2026-11-20
Status: Accepted (repair-post-m4-grill)

## Context

Four normative texts disagreed with the shipped code or with each other. None of them needed a behaviour change; each needed the text to state what the code does, so a reader cannot build against a contract that does not exist.

1. `openspec/specs/stores/spec.md:131` declares `Reserve(ctx context.Context, k CallKey, fp Fingerprint) (Entry, bool, error)`. The shipped port (`core/stores/journal.go`) is `Reserve(ctx, k, tool string, fp Fingerprint, args json.RawMessage) (Entry, bool, error)`, and prose in the same file (`:420`) already requires the tool name and the canonical argument bytes in the entry. The second return is `created`: true for a new reservation.
2. `openspec/specs/stores/spec.md:432` states that domain types carry no schema metadata, and the normative `Checkpoint` block (`:55`) omits a version field, while the shipped `stores.Checkpoint` carries `SchemaVersion`.
3. `openspec/specs/runtime/spec.md:454` says that after a non-`ReadOnly` call begins its committed execution "the shield settles the call". The shipped shield (`std/shield.go`) covers `SideEffect` only, and the same file says the cancel shield applies to `SideEffect` (`:114`, `:207`).
4. `openspec/specs/messages/spec.md:53` places `Seq` on `BlockBase` but names no writer.

## Decision

1. **The shipped `Journal.Reserve` signature is normative.** The declaration block is corrected to carry the tool name and argument bytes. The prose at `:420` is the authority for why: journal reconciliation must read the tool and the exact arguments an attempt used, without reconstructing them from a history that projection may change.
2. **`Checkpoint.SchemaVersion` is the single recorded exception to "domain types carry no schema metadata".** The field stays. `PlanResume` refuses a checkpoint written by a newer schema from the domain value, and the envelope version never reaches that path; removing the field would change an exported signature and ripple into the postgres, MCP and eino adapters for no functional gain. The exception is added to the normative `Checkpoint` block and documented on the field. Store equality normalises a zero value to the registry's current version, so a checkpoint built without the field compares equal to a decoded one.
3. **The shield settles `SideEffect` calls only.** The runtime sentence is corrected: cancellation settles a committed `SideEffect` call; an interrupted `Idempotent` call is not shielded, its journal entry stays reserved, and resume reconciles it through the uncertainty path (`Verify`). Re-executing an idempotent call is safe by the effect taxonomy, which is why the shield does not need to cover it. The `ReadOnly` rule in the same paragraph is unchanged.
4. **`BlockBase.Seq` is adapter-owned.** The stream and transport bridges that assign event sequence numbers write it; core stamps `Origin` only. The messages spec states this beside the field so a reader does not expect core to populate it.

## Consequences

- `task spec:types` reports `match` for the `Journal` block and the `Checkpoint` block once regenerated.
- The compatibility exception is visible in one place instead of being inferred from code.
- An interrupted idempotent call is documented as reconciling through uncertainty rather than through the shield; no code changes.
- No port, signature or behaviour changes, and no new capability or scenario.

## References

- `openspec/specs/stores/spec.md:131` - the `Journal` declaration block.
- `openspec/specs/stores/spec.md:420` - journal recovery discovery and argument evidence.
- `openspec/specs/stores/spec.md:432` - the record-envelope rule.
- `openspec/specs/runtime/spec.md:454` - cancellation by effect.
- `openspec/specs/messages/spec.md:53` - `BlockBase`.
- `docs/adr/0205-declarations-sync-with-shipped-ports.md` - the prior declaration sync.
- `docs/design/compatibility.md` - the frozen port contract.