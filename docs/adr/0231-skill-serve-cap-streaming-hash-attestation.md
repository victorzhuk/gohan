# ADR-0231: Skill serving, streaming hashes and attestation

Status: accepted · Amends ADR-0227 · Origin: v0.4.2 final review (2026-11-30)

## Decision

The filesystem source applies the 64 MiB cap to served resources. An oversized file fails at open. A file that grows past the cap fails its read without delivering the excess byte. The wrapper exposes only `Read` and `Close`, including to `io.Copy`. Resource hashes stream through one buffer and are recomputed on every `List` and `Load`. The hash attests that read, not a later `Resource` call. `load_skill` serves a pinned skill only when its loaded hash matches the pin.

## Context and evidence

The earlier source capped hashing but returned the raw file when serving. Hashing buffered the complete resource. A resource could change after the hash was computed.

## Consequences

The source checks an already oversized file before reading it. Hashing uses one 32 KiB buffer per walk. Each refresh still scans the tree, which detects same-size changes. A skills-directory writer is inside the trust boundary. The pin is not a read-time integrity check.
