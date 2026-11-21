package e2b

import (
	"bufio"
	"strings"
	"testing"
	"time"
)

// panicBody panics on the first read: a transport explosion inside the
// exec stream.
type panicBody struct{}

func (p *panicBody) Read([]byte) (int, error) { panic("transport exploded") }

func (p *panicBody) Close() error { return nil }

// TestDrainRecoversPanic proves a panic in the reader goroutine becomes a
// frame error, the channel closes exactly once and the reader exits.
func TestDrainRecoversPanic(t *testing.T) {
	t.Parallel()
	body := &panicBody{}
	stream := &execStream{body: body, br: bufio.NewReader(body)}
	frames := make(chan execFrame, 1)
	done := make(chan struct{})
	go stream.drain(frames, done)

	select {
	case f := <-frames:
		if f.err == nil || !strings.Contains(f.err.Error(), "stream reader panic") {
			t.Fatalf("frame err = %v, want a stream reader panic", f.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no frame delivered after the reader panic")
	}

	select {
	case _, ok := <-frames:
		if ok {
			t.Fatal("unexpected frame after the panic error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("frames channel not closed after the reader exited")
	}
}
