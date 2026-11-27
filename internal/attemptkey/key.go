// Package attemptkey holds the context key under which core/chains carries
// a model call's served attempt record. core/chains reads and writes it
// through chains.WithAttempt and chains.AttemptFrom; a step that fuses the
// record into its per-call state answers the key from Context.Value
// directly, so the record costs no separate context allocation.
package attemptkey

// Key identifies a *chains.Attempt in a context. Lookups run through
// Context.Value, so every wrapper on the call path preserves the record.
type Key struct{}
