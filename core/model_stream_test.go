package gohan

import (
	"context"
	"errors"
	"iter"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type streamEvent struct {
	chunk types.ModelChunk
	err   error
}

// fakeProvider replays events, then holds the read open until ctx is done.
// release closes when the provider stream is torn down, whatever the cause.
type fakeProvider struct {
	profile  types.ModelProfile
	events   []streamEvent
	mu       sync.Mutex
	released bool
	release  chan struct{}
	once     sync.Once
}

func newFakeProvider(timeout types.ModelTimeout, events ...streamEvent) *fakeProvider {
	return &fakeProvider{
		profile: types.ModelProfile{
			Name:         "fake",
			LatencyClass: types.Interactive,
			Timeout:      timeout,
		},
		release: make(chan struct{}),
		events:  events,
	}
}

func (f *fakeProvider) Profile() types.ModelProfile { return f.profile }

func (f *fakeProvider) Generate(ctx context.Context, _ types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(yield func(types.ModelChunk, error) bool) {
		defer f.markReleased()
		for _, ev := range f.events {
			if !yield(ev.chunk, ev.err) {
				return
			}
			if ev.err != nil || ev.chunk.Finish != "" {
				return
			}
		}
		<-ctx.Done()
		yield(types.ModelChunk{}, ctx.Err())
	}
}

func (f *fakeProvider) markReleased() {
	f.mu.Lock()
	f.released = true
	f.mu.Unlock()
	f.once.Do(func() { close(f.release) })
}

func (f *fakeProvider) wasReleased() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.released
}

func textChunk(s string) streamEvent {
	return streamEvent{chunk: types.ModelChunk{Kind: types.DeltaText, Delta: s}}
}

func finishChunk() streamEvent {
	return streamEvent{chunk: types.ModelChunk{Finish: types.FinishStop}}
}

func collect(t *testing.T, s *ModelStream, ctx context.Context, req types.ModelRequest) ([]types.ModelChunk, error) {
	t.Helper()
	var chunks []types.ModelChunk
	for c, err := range s.Generate(ctx, req) {
		if err != nil {
			return chunks, err
		}
		chunks = append(chunks, c)
	}
	return chunks, nil
}

func TestModelStream(t *testing.T) {
	req := types.ModelRequest{}

	t.Run("model.early-break-releases", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute},
				textChunk("a"), textChunk("b"))
			s := newModelStream(p, WithChunkBuffer(streamBuffer))
			n := 0
			for _, err := range s.Generate(context.Background(), req) {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				n++
				if n == 1 {
					break
				}
			}
			// The iterator must return only after the provider pump and the
			// timed reader have exited; no synctest.Wait may be needed to
			// observe the release.
			if !p.wasReleased() {
				t.Fatal("provider stream not released after early break")
			}
			select {
			case <-p.release:
			default:
				t.Fatal("provider stream not released after early break")
			}
			if n != 1 {
				t.Fatalf("got %d chunks, want 1", n)
			}
		})
	})

	t.Run("model.cancel-returns-promptly", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute})
			s := newModelStream(p, WithChunkBuffer(streamBuffer))
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() {
				_, err := collect(t, s, ctx, req)
				done <- err
			}()
			synctest.Wait()
			cancel()
			err := <-done
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("got %v, want context.Canceled", err)
			}
			synctest.Wait()
			if !p.wasReleased() {
				t.Fatal("provider stream not released after cancellation")
			}
		})
	})

	t.Run("model.first-chunk-timeout-transient", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute})
			s := newModelStream(p, WithChunkBuffer(streamBuffer))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := collect(t, s, ctx, req)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok {
				t.Fatalf("got %v, want *types.ModelError", err)
			}
			if me.Class != types.ClassTransient {
				t.Fatalf("got class %d, want ClassTransient", me.Class)
			}
		})
	})

	t.Run("model.idle-timeout-permanent", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute},
				textChunk("a"))
			s := newModelStream(p, WithChunkBuffer(streamBuffer))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			_, err := collect(t, s, ctx, req)
			me, ok := errors.AsType[*types.ModelError](err)
			if !ok {
				t.Fatalf("got %v, want *types.ModelError", err)
			}
			if me.Class != types.ClassPermanent {
				t.Fatalf("got class %d, want ClassPermanent", me.Class)
			}
		})
	})

	t.Run("idle timeout with first chunk timeout disabled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := newFakeProvider(types.ModelTimeout{}, textChunk("a"))
			s := newModelStream(p, WithStreamTimeouts(map[types.LatencyClass][3]time.Duration{
				types.Interactive: {0, 0, time.Second},
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			chunks, err := collect(t, s, ctx, req)
			if len(chunks) != 1 || chunks[0].Delta != "a" {
				t.Fatalf("chunks = %+v, want the first text chunk", chunks)
			}
			if me, ok := errors.AsType[*types.ModelError](err); !ok || me.Class != types.ClassPermanent {
				t.Fatalf("err = %v, want permanent idle timeout", err)
			}
		})
	})

	t.Run("first chunk timeout with idle timeout disabled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			p := newFakeProvider(types.ModelTimeout{}, textChunk("a"))
			s := newModelStream(p, WithStreamTimeouts(map[types.LatencyClass][3]time.Duration{
				types.Interactive: {0, time.Second, 0},
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			chunks, err := collect(t, s, ctx, req)
			if len(chunks) != 1 || chunks[0].Delta != "a" {
				t.Fatalf("chunks = %+v, want the first text chunk", chunks)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("err = %v, want caller deadline", err)
			}
		})
	})

	t.Run("normal drain", func(t *testing.T) {
		p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute},
			textChunk("a"), textChunk("b"), finishChunk())
		s := newModelStream(p, WithChunkBuffer(streamBuffer))
		chunks, err := collect(t, s, context.Background(), req)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(chunks) != 3 || chunks[2].Finish != types.FinishStop {
			t.Fatalf("got %d chunks, want 3 ending in FinishStop", len(chunks))
		}
	})

	t.Run("mid-stream provider failure", func(t *testing.T) {
		want := &types.ModelError{Class: types.ClassRateLimited, Provider: "fake", Err: errors.New("boom")}
		p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute},
			textChunk("a"), streamEvent{err: want})
		s := newModelStream(p, WithChunkBuffer(streamBuffer))
		_, err := collect(t, s, context.Background(), req)
		me, ok := errors.AsType[*types.ModelError](err)
		if !ok {
			t.Fatalf("got %v, want *types.ModelError", err)
		}
		if me.Class != types.ClassRateLimited {
			t.Fatalf("got class %d, want ClassRateLimited", me.Class)
		}
	})

	t.Run("terminal read delivers chunk and error", func(t *testing.T) {
		want := &types.ModelError{Class: types.ClassRateLimited, Provider: "fake", Err: errors.New("boom")}
		tail := types.ModelChunk{Kind: types.DeltaText, Delta: "tail", Usage: &types.Usage{InputTokens: 4, OutputTokens: 2}}
		p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute},
			textChunk("a"), streamEvent{chunk: tail, err: want})
		s := newModelStream(p, WithChunkBuffer(streamBuffer))
		var got []streamEvent
		for c, err := range s.Generate(context.Background(), req) {
			got = append(got, streamEvent{chunk: c, err: err})
		}
		if len(got) != 2 {
			t.Fatalf("got %d tuples, want 2", len(got))
		}
		if got[0].chunk.Delta != "a" || got[0].err != nil {
			t.Errorf("first tuple = %+v/%v, want the advisory chunk", got[0].chunk, got[0].err)
		}
		if !errors.Is(got[1].err, want) {
			t.Fatalf("err = %v, want the provider error", got[1].err)
		}
		if got[1].chunk != tail {
			t.Errorf("chunk = %+v, want the provider's terminal chunk", got[1].chunk)
		}
	})
}

func TestModelStreamClosedBufferPreservesTerminalError(t *testing.T) {
	req := types.ModelRequest{}
	failErr := errors.New("provider gone")

	type tuple struct {
		chunk types.ModelChunk
		err   error
	}
	drain := func(s *ModelStream, ctx context.Context) []tuple {
		var got []tuple
		for c, err := range s.Generate(ctx, req) {
			got = append(got, tuple{c, err})
		}
		return got
	}
	assertTerminal := func(t *testing.T, got []tuple) {
		t.Helper()
		if len(got) == 0 {
			t.Fatalf("no tuples yielded")
		}
		last := got[len(got)-1]
		if last.err == nil {
			t.Fatalf("stream completed cleanly after %d chunks", len(got)-1)
		}
		if last.chunk != (types.ModelChunk{}) {
			t.Fatalf("terminal tuple carries chunk %+v", last.chunk)
		}
		for _, tr := range got[:len(got)-1] {
			if tr.err != nil {
				t.Fatalf("error tuple before terminal: %v", tr.err)
			}
		}
	}

	builders := map[string]func() (*ModelStream, context.Context, context.CancelFunc){
		"provider-failure": func() (*ModelStream, context.Context, context.CancelFunc) {
			// Many yield boundaries per iteration: the closed-buffer
			// versus terminal-error window is the consumer's re-entry
			// into the main select, so every returned chunk is one
			// sample of it.
			events := make([]streamEvent, 0, 2001)
			for i := 0; i < 2000; i++ {
				events = append(events, textChunk("a"))
			}
			events = append(events, streamEvent{err: failErr})
			p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute},
				events...)
			return newModelStream(p, WithChunkBuffer(streamBuffer)), context.Background(), func() {}
		},
		"first-chunk-expiry": func() (*ModelStream, context.Context, context.CancelFunc) {
			p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Millisecond, Idle: time.Minute})
			return newModelStream(p, WithChunkBuffer(streamBuffer)), context.Background(), func() {}
		},
		"idle-expiry": func() (*ModelStream, context.Context, context.CancelFunc) {
			p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Millisecond},
				textChunk("a"))
			return newModelStream(p, WithChunkBuffer(streamBuffer)), context.Background(), func() {}
		},
		"cancellation": func() (*ModelStream, context.Context, context.CancelFunc) {
			p := newFakeProvider(types.ModelTimeout{FirstChunk: time.Minute, Idle: time.Minute},
				textChunk("a"))
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return newModelStream(p, WithChunkBuffer(streamBuffer)), ctx, cancel
		},
	}

	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			for i := 0; i < 200; i++ {
				s, ctx, cancel := build()
				got := drain(s, ctx)
				cancel()
				assertTerminal(t, got)
			}
		})
	}
}
