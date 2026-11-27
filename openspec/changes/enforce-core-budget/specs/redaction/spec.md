## ADDED Requirements

### Requirement: Tenant redaction key source

The redaction key source MUST be owned by `github.com/victorzhuk/gohan/std/redact` and MUST provide this interface:

```go
type KeySource interface {
	Key(ctx context.Context, tenant string) ([]byte, error)
}
```

#### Scenario: Pseudonyms use the active tenant's key
ID: `redaction.tokens-use-tenant-key`
- WHEN a redactor handles the same detected value and session ID for two tenants with different configured keys
- THEN each tenant receives the token derived from its own key

## MODIFIED Requirements

### Requirement: Redaction failure fails closed

A Detector, Redactor or `redact.KeySource` error MUST fail the turn before unredacted content passes the redaction placement. The harness MUST NOT continue with raw entities in the prompt, stores or output.

#### Scenario: detector outage fails the turn
ID: `redaction.failure-fails-closed`
- WHEN the detector errors during input redaction
- THEN the turn fails with the redaction error and no raw content reaches the model or any store
