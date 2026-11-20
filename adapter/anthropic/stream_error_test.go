package anthropic

import (
	"errors"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestStreamErrorMalformedFrame(t *testing.T) {
	snippet := strings.Repeat("x", 300)
	raw := []byte(`{"error": ` + snippet + `}`)
	var gotErr error
	streamError(raw, func(_ types.ModelChunk, err error) bool {
		gotErr = err
		return false
	})
	if gotErr == nil {
		t.Fatal("streamError() error = nil, want a ModelError")
	}
	var me *types.ModelError
	if !errors.As(gotErr, &me) {
		t.Fatalf("error = %v (%T), want a *types.ModelError", gotErr, gotErr)
	}
	if me.Class != types.ClassPermanent {
		t.Errorf("Class = %v, want ClassPermanent for an undecodable frame", me.Class)
	}
	if me.Provider != providerName {
		t.Errorf("Provider = %q, want %q", me.Provider, providerName)
	}
	msg := me.Err.Error()
	if !strings.Contains(msg, "malformed error frame") {
		t.Errorf("error = %q, want it to name the malformed frame", msg)
	}
	if !strings.Contains(msg, snippet[:32]) {
		t.Errorf("error = %q, want a snippet of the raw frame", msg)
	}
	if strings.Contains(msg, snippet) {
		t.Errorf("error carries the full %d-byte frame, want at most 256 bytes", len(snippet))
	}
	if len(msg) > 400 {
		t.Errorf("error is %d bytes, want the snippet bounded well under the frame size", len(msg))
	}
}

func TestStreamErrorClassifiedFrame(t *testing.T) {
	var gotErr error
	streamError([]byte(`{"type":"error","error":{"type":"insufficient_quota","message":"slow down"}}`), func(_ types.ModelChunk, err error) bool {
		gotErr = err
		return false
	})
	var me *types.ModelError
	if !errors.As(gotErr, &me) {
		t.Fatalf("error = %v (%T), want a *types.ModelError", gotErr, gotErr)
	}
	if me.Class != types.ClassRateLimited {
		t.Errorf("Class = %v, want ClassRateLimited for a decodable rate-limit frame", me.Class)
	}
	if got := me.Err.Error(); got != "slow down" {
		t.Errorf("message = %q, want the provider message", got)
	}
}
