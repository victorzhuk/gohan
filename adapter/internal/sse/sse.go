// Package sse decodes Server-Sent Events for the provider adapters.
package sse

import (
	"errors"
	"io"
	"iter"
)

// MaxFrame bounds the aggregate retained bytes of one frame.
const MaxFrame = 8 << 20

// ErrFrameTooLarge reports a frame whose retained bytes exceed MaxFrame.
var ErrFrameTooLarge = errors.New("gohan: sse frame exceeds 8 MiB")

// Frame is one complete event. Data is the data field values joined by "\n".
type Frame struct {
	Event string
	Data  []byte
}

const readSize = 64 << 10

// utf8BOM is the byte order mark stripped from the start of the stream.
const utf8BOM = "\xef\xbb\xbf"

var candidateNames = [candFresh + 1]string{
	candData:  "data",
	candEvent: "event",
}

// Field-name match states. Only a candidate prefix is retained: once the
// name diverges from both candidates nothing more is buffered.
const (
	candNone = iota
	candData
	candEvent
	candFresh
)

// Line parse states.
const (
	fieldNone = iota
	fieldName
	fieldValue
	fieldSkip
)

// decoder walks the stream field by field without buffering a line whole.
// A carriage return read last in a fragment stays pending until the next
// byte shows whether it frames a line end or is content, so a framing CR
// never counts toward the frame cap and a CRLF blank line still delimits.
type decoder struct {
	pending bool

	// event holds the frame event name: the committed name, or the
	// replacement being accumulated in its place.
	event  []byte
	data   []byte
	values int

	field    int
	cand     int
	name     []byte
	isData   bool
	valStart bool
}

// Frames yields each complete frame in r and stops reading when the
// consumer stops. Buffers are reused: Frame is valid only until the next
// iteration step. A read failure or an oversized frame ends the sequence
// with one error. One leading UTF-8 byte order mark is stripped.
func Frames(r io.Reader) iter.Seq2[Frame, error] {
	return func(yield func(Frame, error) bool) {
		d := &decoder{cand: candFresh}
		buf := make([]byte, readSize)
		// held keeps the leading bytes in buf while they may still
		// complete the leading byte order mark, so the next read fills the
		// remainder. atStart stays true until the mark is settled.
		held := 0
		atStart := true
		for {
			var n int
			var rerr error
			start := 0
			if atStart {
				var read int
				read, rerr = r.Read(buf[held:])
				n = held + read
				for start < n && start < len(utf8BOM) && buf[start] == utf8BOM[start] {
					start++
				}
				switch {
				case start == len(utf8BOM):
					atStart = false
				case start < n:
					// A held byte diverges from the mark: it is content.
					atStart = false
					start = 0
				case rerr != nil:
					// The stream ended inside the mark: the held bytes are content.
					atStart = false
					start = 0
				default:
					held = n
					continue
				}
			} else {
				n, rerr = r.Read(buf)
			}
			for i := start; i < n; {
				if d.pending {
					d.pending = false
					if buf[i] == '\n' {
						i++
						if !d.lineEnd(yield) {
							return
						}
						continue
					}
					if !d.content('\r', yield) {
						return
					}
				}
				switch buf[i] {
				case '\n':
					i++
					if !d.lineEnd(yield) {
						return
					}
				case '\r':
					i++
					d.pending = true
				default:
					if d.field == fieldSkip {
						i = d.skipRun(buf[:n], i)
						continue
					}
					if d.field == fieldValue {
						var ok bool
						i, ok = d.valueRun(buf[:n], i, yield)
						if !ok {
							return
						}
						continue
					}
					if !d.content(buf[i], yield) {
						return
					}
					i++
				}
			}
			if rerr == nil {
				continue
			}
			if !errors.Is(rerr, io.EOF) {
				yield(Frame{}, rerr)
				return
			}
			// The stream closed: a carriage return held pending frames the
			// final line end, and the open final line closes before the
			// queued frame is delivered.
			d.pending = false
			if !d.lineEnd(yield) {
				return
			}
			if d.values > 0 {
				if !yield(Frame{Event: string(d.event), Data: d.data}, nil) {
					return
				}
			}
			return
		}
	}
}

// skipRun drops the bytes of a discarded field up to the next line-ending
// byte and returns its index.
func (d *decoder) skipRun(buf []byte, i int) int {
	j := i + 1
	for j < len(buf) && buf[j] != '\n' && buf[j] != '\r' {
		j++
	}
	return j
}

// valueRun appends one run of value bytes after the optional leading space
// strip. The cap is checked before the append, so retention never passes
// MaxFrame and exactly MaxFrame is admitted.
func (d *decoder) valueRun(buf []byte, i int, yield func(Frame, error) bool) (int, bool) {
	j := i + 1
	for j < len(buf) && buf[j] != '\n' && buf[j] != '\r' {
		j++
	}
	p := buf[i:j]
	if d.valStart {
		d.valStart = false
		if p[0] == ' ' {
			p = p[1:]
			if len(p) == 0 {
				return j, true
			}
		}
	}
	if d.retained()+len(p) > MaxFrame {
		yield(Frame{}, ErrFrameTooLarge)
		return i, false
	}
	if d.isData {
		d.data = append(d.data, p...)
	} else {
		d.event = append(d.event, p...)
	}
	return j, true
}

// valueByte is the single-byte path of valueRun for a pending carriage
// return proven to be content.
func (d *decoder) valueByte(b byte, yield func(Frame, error) bool) bool {
	if d.valStart {
		d.valStart = false
		if b == ' ' {
			return true
		}
	}
	if d.retained()+1 > MaxFrame {
		yield(Frame{}, ErrFrameTooLarge)
		return false
	}
	if d.isData {
		d.data = append(d.data, b)
	} else {
		d.event = append(d.event, b)
	}
	return true
}

// content feeds one non-line-ending byte, such as a pending carriage
// return proven to be content.
func (d *decoder) content(b byte, yield func(Frame, error) bool) bool {
	switch d.field {
	case fieldSkip:
		return true
	case fieldValue:
		return d.valueByte(b, yield)
	case fieldName:
		if b == ':' {
			return d.resolve(yield)
		}
		d.nameByte(b)
		return true
	default:
		d.field = fieldName
		if b == ':' {
			d.field = fieldSkip
			return true
		}
		d.nameByte(b)
		return true
	}
}

// nameByte retains b only while the name still extends a candidate field
// name; a diverging name keeps nothing and drops the rest of the line.
func (d *decoder) nameByte(b byte) {
	switch d.cand {
	case candNone:
		return
	case candFresh:
		switch b {
		case 'd':
			d.cand = candData
		case 'e':
			d.cand = candEvent
		default:
			d.cand = candNone
			d.name = d.name[:0]
			return
		}
	default:
		want := candidateNames[d.cand]
		if len(d.name) >= len(want) || want[len(d.name)] != b {
			d.cand = candNone
			d.name = d.name[:0]
			return
		}
	}
	d.name = append(d.name, b)
}

// resolve closes a field name at a colon and opens its value. Only a
// complete candidate name opens a field; a prefix of it, such as d or
// even, is discarded with the rest of the line. A second data value joins
// the frame data behind a separator that counts toward the cap. A new
// event value replaces the buffered name in place, so obsolete event
// bytes never count toward the cap.
func (d *decoder) resolve(yield func(Frame, error) bool) bool {
	switch {
	case d.cand == candData && len(d.name) == len(candidateNames[candData]):
		d.isData = true
		if d.values > 0 {
			if d.retained()+1 > MaxFrame {
				yield(Frame{}, ErrFrameTooLarge)
				return false
			}
			d.data = append(d.data, '\n')
		}
		d.values++
	case d.cand == candEvent && len(d.name) == len(candidateNames[candEvent]):
		d.isData = false
		d.event = d.event[:0]
	default:
		d.field = fieldSkip
		return true
	}
	d.field = fieldValue
	d.valStart = true
	return true
}

// lineEnd closes one line. A name without a colon carries an empty value;
// an event value is already buffered in the event slot. A blank line
// yields the queued frame, if any, and always drops a queued event name.
func (d *decoder) lineEnd(yield func(Frame, error) bool) bool {
	switch d.field {
	case fieldName:
		if !d.resolve(yield) {
			return false
		}
	case fieldNone:
		if d.values > 0 {
			if !yield(Frame{Event: string(d.event), Data: d.data}, nil) {
				return false
			}
		}
		d.event = d.event[:0]
		d.data = d.data[:0]
		d.values = 0
	}
	d.field = fieldNone
	d.cand = candFresh
	d.name = d.name[:0]
	d.valStart = false
	return true
}

// retained counts the frame bytes held so far: data values, their
// separators and the event buffer, which holds the committed name or the
// replacement being accumulated for it.
func (d *decoder) retained() int {
	return len(d.data) + len(d.event)
}
