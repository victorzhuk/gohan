package e2b

import (
	"os"
	"testing"

	"github.com/victorzhuk/gohan/testkit/sandboxtest"
)

// TestSandboxConformance is the single binding file between the E2B
// adapter and the shared conformance suite. It owns no scenario id.
// The skip guard keeps the short test lane free of the live-credential
// requirement.
func TestSandboxConformance(t *testing.T) {
	if testing.Short() || os.Getenv("E2B_API_KEY") == "" {
		t.Skip("gohan: conformance run needs a live E2B credential; skipped")
	}
	f, err := NewFactory()
	if err != nil {
		t.Fatalf("e2b factory: %v", err)
	}
	sandboxtest.Sandbox(t, f)
}
