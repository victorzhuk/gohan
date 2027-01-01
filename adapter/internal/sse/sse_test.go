package sse

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func collect(input string) ([]Frame, []error) {
	return collectReader(strings.NewReader(input))
}

func collectReader(r io.Reader) ([]Frame, []error) {
	var frames []Frame
	var errs []error
	for f, err := range Frames(r) {
		if err != nil {
			errs = append(errs, err)
			continue
		}
		frames = append(frames, Frame{Event: f.Event, Data: append([]byte(nil), f.Data...)})
	}
	return frames, errs
}

// chunkReader returns its parts as separate reads, so a byte can be held
// at a read boundary.
type chunkReader struct {
	parts  [][]byte
	i, off int
}

func (r *chunkReader) Read(p []byte) (int, error) {
	for r.i < len(r.parts) {
		part := r.parts[r.i][r.off:]
		if len(part) == 0 {
			r.i++
			r.off = 0
			continue
		}
		n := copy(p, part)
		r.off += n
		return n, nil
	}
	return 0, io.EOF
}

type failReader struct{ err error }

func (r failReader) Read([]byte) (int, error) { return 0, r.err }

type countReader struct {
	r io.Reader
	n int
}

func (c *countReader) Read(p []byte) (int, error) {
	c.n++
	return c.r.Read(p)
}

func TestFrames(t *testing.T) {
	t.Run("model.sse-frame-decoding", func(t *testing.T) {
		t.Run("multiline data joins with newline", func(t *testing.T) {
			frames, errs := collect("data: a\ndata: b\n\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if got := string(frames[0].Data); got != "a\nb" {
				t.Fatalf("data %q, want %q", got, "a\nb")
			}
		})

		t.Run("one optional space is removed", func(t *testing.T) {
			cases := []struct {
				name  string
				input string
				want  string
			}{
				{"single space", "data: x\n\n", "x"},
				{"second space kept", "data:  y\n\n", " y"},
				{"tab kept", "data:\tt\n\n", "\tt"},
			}
			for _, tc := range cases {
				frames, errs := collect(tc.input)
				if len(frames) != 1 || len(errs) != 0 {
					t.Fatalf("%s: frames %d errs %d, want one frame and no error", tc.name, len(frames), len(errs))
				}
				if got := string(frames[0].Data); got != tc.want {
					t.Fatalf("%s: data %q, want %q", tc.name, got, tc.want)
				}
			}
		})

		t.Run("crlf line endings", func(t *testing.T) {
			frames, errs := collect("data: x\r\nevent: m\r\ndata: y\r\n\r\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if frames[0].Event != "m" || string(frames[0].Data) != "x\ny" {
				t.Fatalf("event %q data %q, want event %q data %q", frames[0].Event, frames[0].Data, "m", "x\ny")
			}
		})

		t.Run("comments and unknown fields are ignored", func(t *testing.T) {
			frames, errs := collect(": keep-alive\nid: 7\nretry: 100\ndata: v\n\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if got := string(frames[0].Data); got != "v" {
				t.Fatalf("data %q, want %q", got, "v")
			}
		})

		t.Run("bare data field is an empty value", func(t *testing.T) {
			frames, errs := collect("data\n\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if len(frames[0].Data) != 0 {
				t.Fatalf("data %q, want empty", frames[0].Data)
			}
		})

		t.Run("queued frame is delivered at eof", func(t *testing.T) {
			frames, errs := collect("event: message_stop\ndata: {}")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if frames[0].Event != "message_stop" || string(frames[0].Data) != "{}" {
				t.Fatalf("event %q data %q, want event %q data %q", frames[0].Event, frames[0].Data, "message_stop", "{}")
			}
		})

		t.Run("aggregate limit admits exactly the cap", func(t *testing.T) {
			frames, errs := collect("data: " + strings.Repeat("a", MaxFrame) + "\n\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if len(frames[0].Data) != MaxFrame {
				t.Fatalf("data %d bytes, want %d", len(frames[0].Data), MaxFrame)
			}
		})

		t.Run("aggregate limit fails above the cap", func(t *testing.T) {
			half := strings.Repeat("a", MaxFrame/2+1)
			_, errs := collect("data: " + half + "\ndata: " + half + "\n\n")
			if len(errs) != 1 || !errors.Is(errs[0], ErrFrameTooLarge) {
				t.Fatalf("errs %v, want exactly one ErrFrameTooLarge", errs)
			}
		})

		t.Run("read failure ends the sequence once", func(t *testing.T) {
			var frames int
			var errs []error
			for _, err := range Frames(failReader{err: io.ErrUnexpectedEOF}) {
				if err != nil {
					errs = append(errs, err)
					continue
				}
				frames++
			}
			if frames != 0 || len(errs) != 1 || !errors.Is(errs[0], io.ErrUnexpectedEOF) {
				t.Fatalf("frames %d errs %v, want no frame and exactly one io.ErrUnexpectedEOF", frames, errs)
			}
		})

		t.Run("consumer exit stops reading", func(t *testing.T) {
			cr := &countReader{r: strings.NewReader("data: a\n\ndata: b\n\n")}
			var atStop int
			for _, err := range Frames(cr) {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				atStop = cr.n
				break
			}
			if atStop == 0 {
				t.Fatal("consumer stopped before any read")
			}
			if cr.n != atStop {
				t.Fatalf("reads %d after consumer stop, want %d", cr.n, atStop)
			}
		})

		t.Run("two crlf frames split at blank lines", func(t *testing.T) {
			frames, errs := collect("data: a\r\n\r\ndata: b\r\n\r\n")
			if len(frames) != 2 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want two frames and no error", len(frames), len(errs))
			}
			if got := string(frames[0].Data); got != "a" {
				t.Fatalf("first data %q, want %q", got, "a")
			}
			if got := string(frames[1].Data); got != "b" {
				t.Fatalf("second data %q, want %q", got, "b")
			}
		})

		t.Run("framing cr split at the reader boundary stays within the cap", func(t *testing.T) {
			frames, errs := collectReader(&chunkReader{parts: [][]byte{
				[]byte("data: " + strings.Repeat("a", MaxFrame)),
				[]byte("\r"),
				[]byte("\n\r"),
				[]byte("\n"),
			}})
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if len(frames[0].Data) != MaxFrame {
				t.Fatalf("data %d bytes, want %d", len(frames[0].Data), MaxFrame)
			}
		})

		t.Run("cr at the cap frames the data", func(t *testing.T) {
			frames, errs := collectReader(&chunkReader{parts: [][]byte{
				[]byte("data: " + strings.Repeat("a", MaxFrame)),
				[]byte("\r"),
				[]byte("x\n\n"),
			}})
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %v, want one frame and no error", len(frames), errs)
			}
			if len(frames[0].Data) != MaxFrame {
				t.Fatalf("data %d bytes, want %d", len(frames[0].Data), MaxFrame)
			}
		})

		t.Run("cr only line endings", func(t *testing.T) {
			frames, errs := collect("data: x\revent: m\rdata: y\r\r")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if frames[0].Event != "m" || string(frames[0].Data) != "x\ny" {
				t.Fatalf("event %q data %q, want event %q data %q", frames[0].Event, frames[0].Data, "m", "x\ny")
			}
		})

		t.Run("standalone cr ends the line", func(t *testing.T) {
			frames, errs := collect("data: a\rx\n\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if got := string(frames[0].Data); got != "a" {
				t.Fatalf("data %q, want %q", got, "a")
			}
		})

		t.Run("crlf suppresses one following lf", func(t *testing.T) {
			frames, errs := collect("data: x\r\n\r\ndata: y\r\n\r\n")
			if len(frames) != 2 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want two frames and no error", len(frames), len(errs))
			}
			if string(frames[0].Data) != "x" || string(frames[1].Data) != "y" {
				t.Fatalf("data %q and %q, want x and y", frames[0].Data, frames[1].Data)
			}
		})

		t.Run("long unknown field names are not retained", func(t *testing.T) {
			input := strings.Repeat("x", 1<<20) + "-field: v\ndata: ok\n\n"
			frames, errs := collect(input)
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if got := string(frames[0].Data); got != "ok" {
				t.Fatalf("data %q, want %q", got, "ok")
			}
		})

		t.Run("partial field names are ignored", func(t *testing.T) {
			for _, input := range []string{
				"d:\n\n",
				"e:\n\n",
				"dat:\n\n",
				"even:\n\n",
				"datax: v\n\n",
				"eventx: m\n\n",
			} {
				frames, errs := collect(input)
				if len(frames) != 0 || len(errs) != 0 {
					t.Fatalf("%q: frames %d errs %d, want no frame and no error", input, len(frames), len(errs))
				}
			}
			frames, errs := collect("d: junk\ne: more\ndata: ok\n\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if got := string(frames[0].Data); got != "ok" {
				t.Fatalf("data %q, want %q", got, "ok")
			}
		})

		t.Run("eof closes the final line", func(t *testing.T) {
			cases := []struct {
				name      string
				input     string
				wantEvent string
				wantData  string
			}{
				{"bare data field", "data", "", ""},
				{"colon data field", "data:", "", ""},
				{"terminated bare data field", "data\n", "", ""},
				{"final event line commits its name", "data: x\nevent: m", "m", "x"},
				{"trailing cr is stripped", "data: x\r", "", "x"},
				{"cr terminated bare data field", "data\r", "", ""},
			}
			for _, tc := range cases {
				frames, errs := collect(tc.input)
				if len(frames) != 1 || len(errs) != 0 {
					t.Fatalf("%s: frames %d errs %d, want one frame and no error", tc.name, len(frames), len(errs))
				}
				if frames[0].Event != tc.wantEvent || string(frames[0].Data) != tc.wantData {
					t.Fatalf("%s: event %q data %q, want event %q data %q", tc.name, frames[0].Event, frames[0].Data, tc.wantEvent, tc.wantData)
				}
			}
			for _, input := range []string{"dat", "event: m", ": note"} {
				frames, errs := collect(input)
				if len(frames) != 0 || len(errs) != 0 {
					t.Fatalf("%q: frames %d errs %d, want no frame and no error", input, len(frames), len(errs))
				}
			}
		})

		t.Run("blank line without data drops the queued event", func(t *testing.T) {
			frames, errs := collect("event: m\n\ndata: x\n\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if frames[0].Event != "" || string(frames[0].Data) != "x" {
				t.Fatalf("event %q data %q, want an empty event and data %q", frames[0].Event, frames[0].Data, "x")
			}
		})

		t.Run("replacement event is capped on its own bytes", func(t *testing.T) {
			frames, errs := collect("data: v\nevent: ab\nevent: " + strings.Repeat("a", MaxFrame-1) + "\n\n")
			if len(frames) != 1 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want one frame and no error", len(frames), len(errs))
			}
			if len(frames[0].Event) != MaxFrame-1 || string(frames[0].Data) != "v" {
				t.Fatalf("event %d bytes data %q, want a %d byte event and data %q", len(frames[0].Event), frames[0].Data, MaxFrame-1, "v")
			}
		})

		t.Run("leading byte order mark is skipped", func(t *testing.T) {
			cases := []struct {
				name string
				r    io.Reader
			}{
				{"whole mark", strings.NewReader("\ufeffdata: a\n\n")},
				{"mark split across reads", &chunkReader{parts: [][]byte{
					[]byte("\xef"),
					[]byte("\xbb"),
					[]byte("\xbfdata: a\n\n"),
				}}},
			}
			for _, tc := range cases {
				frames, errs := collectReader(tc.r)
				if len(frames) != 1 || len(errs) != 0 {
					t.Fatalf("%s: frames %d errs %d, want one frame and no error", tc.name, len(frames), len(errs))
				}
				if got := string(frames[0].Data); got != "a" {
					t.Fatalf("%s: data %q, want %q", tc.name, got, "a")
				}
			}
		})

		t.Run("incomplete mark at the start is content", func(t *testing.T) {
			frames, errs := collect("\xef\xbbdata: a\n\n")
			if len(frames) != 0 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want no frame and no error", len(frames), len(errs))
			}
		})

		t.Run("mark after the stream start is content", func(t *testing.T) {
			frames, errs := collect("data: a\n\n\ufeffdata: b\n\ndata: \ufeffc\n\n")
			if len(frames) != 2 || len(errs) != 0 {
				t.Fatalf("frames %d errs %d, want two frames and no error", len(frames), len(errs))
			}
			if got := string(frames[0].Data); got != "a" {
				t.Fatalf("first data %q, want %q", got, "a")
			}
			if got := string(frames[1].Data); got != "\ufeffc" {
				t.Fatalf("second data %q, want %q", got, "\ufeffc")
			}
		})
	})
}
