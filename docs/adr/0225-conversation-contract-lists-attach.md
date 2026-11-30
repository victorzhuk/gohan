# ADR-0225: Conversation contract lists Attach

Status: accepted · Origin: final grill (2026-11-30)

## Decision

The `Conversation` contract in the flow spec lists `Attach(ctx context.Context, runID string, afterSeq int64) iter.Seq2[Event, error]` after `Resume`. The method is already shipped: `gohan.Conversation` has carried it since the streams contract, and the spec prose already describes streams from `Attach`. No behaviour changes.

## Context and evidence

`core/conversation.go` declares `Attach` on the handle interface and the takeover paragraph of the flow spec already states that streams from `Send`, `Resume` and `Attach` follow the error-tuple protocol, but the contract block omitted it. The grill round of 2026-11-30 recorded the omission: the documented handle was narrower than the code ships.

## Consequences

The spec contract matches the shipped handle, and the regenerated types index lists `Attach` like the other conversation methods. Handles may grow in a minor release, so listing a shipped method is documentation, not an API change.
