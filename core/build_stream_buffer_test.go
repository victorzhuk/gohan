package gohan

import (
	"strings"
	"testing"
)

func TestBuildStreamBuffer(t *testing.T) {
	t.Run("streams.negative-buffer-refused", func(t *testing.T) {
		_, err := Build(WithStreamBuffer(-1))
		if err == nil || !strings.Contains(err.Error(), "stream buffer") {
			t.Fatalf("err = %v, want the negative-capacity refusal", err)
		}

		stack, err := Build()
		if err != nil {
			t.Fatal(err)
		}
		if stack.streamBuffer != DefaultStreamBuffer {
			t.Fatalf("omitted streamBuffer = %d, want the default %d", stack.streamBuffer, DefaultStreamBuffer)
		}

		stack, err = Build(WithStreamBuffer(0))
		if err != nil {
			t.Fatal(err)
		}
		if stack.streamBuffer != 0 {
			t.Fatalf("zero streamBuffer = %d, want 0", stack.streamBuffer)
		}

		stack, err = Build(WithStreamBuffer(16))
		if err != nil {
			t.Fatal(err)
		}
		if stack.streamBuffer != 16 {
			t.Fatalf("positive streamBuffer = %d, want 16", stack.streamBuffer)
		}
	})
}
