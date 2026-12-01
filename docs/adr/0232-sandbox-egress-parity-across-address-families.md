# ADR-0232: Sandbox egress parity across address families

Status: accepted · Origin: v0.4.2 final review (2026-11-30)

## Decision

An empty allow list denies external egress under every private-range policy. Allow entries covering denied addresses are stripped in either IP family, including IPv4-mapped ranges. Docker uses `NetworkMode none` for an empty allow list, without requiring `ip6tables`. If built for an empty list, the firewall rules omit private-range and resolver accepts under both policies for both families. The rules still permit loopback and IPv6 neighbor discovery. A nonempty allow list uses an anchor with default-deny IPv4 and IPv6 chains. Docker installs each chain in one administration operation and resolves at most 16 literal allow hosts. Link-local resolvers are refused under both policies and multicast resolvers under `DenyPrivate`.

## Consequences

An image without `ip6tables` fails `Open` when the allow list is nonempty. The networkless path has no firewall dependency. IPv6 destinations are denied unless permitted by the nonempty allow policy. More than 16 literal allow hosts fails `Open`.
