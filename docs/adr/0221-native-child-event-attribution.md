# ADR-0221: Native child event attribution

Date: 2026-11-26
Status: Accepted
Supersedes: none

## Context

A nested native conversation starts a fresh root even though the sub-flow call boundary already creates a child run. The parent needs attribution on live and replayed events. Forwarding child payloads unchanged would bypass the tool-result guard and could disclose arguments, intermediate results, or suspension tokens.

## Decision

An eligible synchronous native conversation uses the child run and session assigned by its call boundary. A private, single-use capability ties adoption to the call, stack, session, and principal. Ambient run identity is not an admission credential. The run has one lease owner.

Only recorded `MaxCost` warnings cross to the parent partition. The parent relay retains the child and tree identities on live attach and replay. Child payloads and terminal events stay local. The typed output uses the existing guarded tool-result path.

## Consequences

A child without a cost warning has no record on the parent partition. This is not a child lifecycle feed. No event kind, transport field, or milestone deferral changes. A future lifecycle feed would need a separate public contract and compatibility review.
