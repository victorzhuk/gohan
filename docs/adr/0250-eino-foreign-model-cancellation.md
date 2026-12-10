# ADR-0250: Eino foreign model stream cancellation

Status: accepted

## Context

[ADR-0247](0247-eino-v0923-and-foreign-model-bridge.md) introduces `NewForeignModel` against Eino v0.9.23. The SDK's `StreamReader.Recv` takes no context. Closing the reader signals the producer but does not interrupt a read already in progress. A separate reader goroutine could stay blocked after the iterator returns.

## Decision

The wrapped model must honor the context passed to `Stream` and terminate its stream on cancellation. The bridge closes the reader before returning. If cancellation occurs during `Recv`, the bridge observes it when `Recv` returns and yields the caller's cause instead of a success chunk or a provider error. The bridge does not start a receive goroutine or close a reader concurrently with a read.

## Consequences

The public signature and dependency pin stay unchanged. Callers must not wrap a model whose producer can leave a read blocked after cancellation. A producer that ignores its context can hold the run open. See the [runtime requirement](../../openspec/specs/runtime/spec.md#requirement-eino-foreign-model-bridge).
