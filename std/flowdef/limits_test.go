package flowdef

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// nestedYAML builds depth nested mappings, each opening one deeper block.
func nestedYAML(depth int) []byte {
	var b strings.Builder
	for i := range depth {
		b.WriteString(strings.Repeat("  ", i))
		fmt.Fprintf(&b, "key%d:\n", i)
	}
	b.WriteString(strings.Repeat("  ", depth))
	b.WriteString("leaf: 1\n")
	return []byte(b.String())
}

func TestFrontendLimits(t *testing.T) {
	t.Run("oversize", func(t *testing.T) {
		fe := Frontend{MaxDefinitionBytes: 32}
		_, err := fe.Parse([]byte(everyVerbYAML))
		if !errors.Is(err, ErrDefinitionTooLarge) {
			t.Fatalf("Parse() error = %v, want ErrDefinitionTooLarge", err)
		}
		big := bytes.Repeat([]byte("a"), DefaultMaxDefinitionBytes+1)
		if _, err := New().Parse(big); !errors.Is(err, ErrDefinitionTooLarge) {
			t.Fatalf("Parse() error = %v, want ErrDefinitionTooLarge at the default cap", err)
		}
	})

	t.Run("step cap", func(t *testing.T) {
		fe := Frontend{MaxSteps: 11}
		_, err := fe.Parse([]byte(everyVerbYAML))
		if !errors.Is(err, ErrDefinitionTooComplex) {
			t.Fatalf("Parse() error = %v, want ErrDefinitionTooComplex", err)
		}
		if !strings.Contains(err.Error(), "12 steps") {
			t.Errorf("error = %q, want the counted step total named", err.Error())
		}
		fe.MaxSteps = 12
		if _, err := fe.Parse([]byte(everyVerbYAML)); err != nil {
			t.Fatalf("Parse() with the raised cap error = %v", err)
		}
	})

	t.Run("yaml depth cap", func(t *testing.T) {
		_, err := New().Parse(nestedYAML(100))
		if !errors.Is(err, ErrDefinitionTooComplex) {
			t.Fatalf("Parse() error = %v, want ErrDefinitionTooComplex", err)
		}
		if !strings.Contains(err.Error(), "nesting depth") {
			t.Errorf("error = %q, want the depth reason", err.Error())
		}
	})

	t.Run("valid definition still parses", func(t *testing.T) {
		fe := Frontend{MaxDefinitionBytes: 1 << 20, MaxSteps: 10000}
		def, err := fe.Parse([]byte(everyVerbYAML))
		if err != nil {
			t.Fatalf("Parse() error = %v", err)
		}
		if def.Name != "greeting" {
			t.Errorf("Name = %q, want greeting", def.Name)
		}
	})
}
