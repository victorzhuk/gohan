package skills

import (
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/sandbox"
)

// Option adjusts a skills registration at New time. Options configure
// wiring only; the catalog contract itself stays fixed.
type Option func(*config)

type config struct {
	store     stores.OutputStore
	maxOutput int
	sandbox   sandbox.ToolSet
	pinned    map[string]string
	trust     types.Trust
	trustSet  bool
}

// WithOutputStore routes resource reads through the store, so payloads
// beyond the inline cap spill whole and history keeps only the excerpt
// and the ref.
func WithOutputStore(s stores.OutputStore) Option {
	return func(c *config) { c.store = s }
}

// WithMaxOutput caps the bytes a resource read keeps inline before the
// rest spills into the output store; unset, the tools-contract default
// applies.
func WithMaxOutput(n int) Option {
	return func(c *config) { c.maxOutput = n }
}

// WithSandbox supplies the sandbox tool set run_skill_script executes
// through. Without it the script tool is not registered at all, so
// scripts stay instructions-only.
func WithSandbox(s sandbox.ToolSet) Option {
	return func(c *config) { c.sandbox = s }
}

// WithPinnedHashes names the hashes a release manifest pinned. A skill
// whose content hash drifts from its pin is disabled at refresh instead
// of silently running different instructions.
func WithPinnedHashes(m map[string]string) Option {
	return func(c *config) { c.pinned = m }
}

// WithTrust overrides the source-derived trust level. Raising trust is
// opt-in because script execution hangs off it: an unknown source type
// never gains it by default.
func WithTrust(t types.Trust) Option {
	return func(c *config) {
		c.trust = t
		c.trustSet = true
	}
}
