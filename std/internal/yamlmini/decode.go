package yamlmini

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Decode parses one restricted YAML document. Mappings decode to
// map[string]any, sequences to []any, scalars to string, int64, json.Number
// (a non-integer JSON number, kept verbatim), bool or nil.
func Decode(src []byte) (any, error) {
	src = bytes.ReplaceAll(src, []byte("\r"), nil)
	lines, err := splitLines(src)
	if err != nil {
		return nil, err
	}
	if len(lines) == 0 {
		return nil, nil
	}
	d := &decoder{lines: lines}
	root, err := d.parseBlock(lines[0].indent)
	if err != nil {
		return nil, err
	}
	if d.pos < len(d.lines) {
		ln := d.lines[d.pos]
		return nil, errAt(ln.no, fmt.Sprintf("indent %d matches no open block", ln.indent))
	}
	return root, nil
}

type line struct {
	indent int
	text   string
	no     int
}

type decoder struct {
	lines []line
	pos   int
	depth int
}

// maxDepth bounds mapping and sequence nesting, so a pathological document
// fails with a line-named error instead of recursing unboundedly.
const maxDepth = 64

// ErrDepthExceeded reports a document nesting deeper than maxDepth.
var ErrDepthExceeded = errors.New("nesting depth exceeds 64")

var (
	mapKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)
	// JSON integral spelling; leading-zero forms fall through to strings.
	plainIntRe   = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)
	jsonNumberRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)
)

func splitLines(src []byte) ([]line, error) {
	var lines []line
	seenDoc := false
	for i, raw := range strings.Split(string(src), "\n") {
		no := i + 1
		j := 0
		tab := false
		for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t') {
			if raw[j] == '\t' {
				tab = true
			}
			j++
		}
		text := strings.TrimRight(raw[j:], " \t\r")
		if text == "" {
			continue
		}
		if tab {
			return nil, errAt(no, "tab in indentation")
		}
		if strings.HasPrefix(text, "#") {
			continue
		}
		if text == "---" || text == "--- " || strings.HasPrefix(text, "--- ") {
			if seenDoc {
				return nil, errAt(no, "second document")
			}
			if text != "---" {
				return nil, errAt(no, "content after document start marker")
			}
			seenDoc = true
			continue
		}
		if text == "..." || text == "... " || strings.HasPrefix(text, "... ") {
			return nil, errAt(no, "document end marker not supported")
		}
		seenDoc = true
		lines = append(lines, line{indent: j, text: text, no: no})
	}
	return lines, nil
}

func (d *decoder) parseBlock(indent int) (any, error) {
	return d.parseBlockMode(indent, false)
}

func (d *decoder) parseBlockMode(indent int, seqStopsAtKey bool) (any, error) {
	if d.depth >= maxDepth {
		return nil, fmt.Errorf("yamlmini: line %d: %w", d.lines[d.pos].no, ErrDepthExceeded)
	}
	d.depth++
	defer func() { d.depth-- }()
	if isItemLine(d.lines[d.pos].text) {
		return d.parseSeq(indent, seqStopsAtKey)
	}
	return d.parseMap(indent)
}

func (d *decoder) parseMap(indent int) (any, error) {
	first := d.lines[d.pos]
	key, rest, err := splitEntry(first.text, first.no)
	if err != nil {
		return nil, err
	}
	return d.parseMapInto(map[string]any{}, indent, key, rest, first.no)
}

// parseMapInto stores the first entry, whose line the caller has not yet
// consumed, then stores sibling entries at exactly indent.
func (d *decoder) parseMapInto(
	m map[string]any,
	indent int,
	key, rest string,
	no int,
) (any, error) {
	if err := d.setEntry(m, key, rest, no, indent); err != nil {
		return nil, err
	}
	for d.pos < len(d.lines) {
		ln := d.lines[d.pos]
		if ln.indent < indent {
			return m, nil
		}
		if ln.indent > indent {
			return nil, errAt(ln.no, fmt.Sprintf("indent %d matches no open block", ln.indent))
		}
		k, r, err := splitEntry(ln.text, ln.no)
		if err != nil {
			return nil, err
		}
		if err := d.setEntry(m, k, r, ln.no, indent); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (d *decoder) setEntry(m map[string]any, key, rest string, no, indent int) error {
	d.pos++
	if _, dup := m[key]; dup {
		return errAt(no, fmt.Sprintf("duplicate key %q", key))
	}
	if rest == "" {
		if d.pos < len(d.lines) {
			next := d.lines[d.pos]
			if next.indent > indent {
				v, err := d.parseBlock(next.indent)
				if err != nil {
					return err
				}
				m[key] = v
				return nil
			}
			if next.indent == indent && isItemLine(next.text) {
				v, err := d.parseBlockMode(indent, true)
				if err != nil {
					return err
				}
				m[key] = v
				return nil
			}
		}
		m[key] = nil
		return nil
	}
	v, err := parseScalar(rest, no)
	if err != nil {
		return err
	}
	m[key] = v
	return nil
}

func (d *decoder) parseSeq(indent int, stopAtKey bool) (any, error) {
	seq := []any{}
	for d.pos < len(d.lines) {
		ln := d.lines[d.pos]
		if ln.indent < indent {
			return seq, nil
		}
		if ln.indent > indent {
			return nil, errAt(ln.no, fmt.Sprintf("indent %d matches no open block", ln.indent))
		}
		if !isItemLine(ln.text) {
			if stopAtKey {
				return seq, nil
			}
			return nil, errAt(ln.no, "expected list item")
		}
		raw := ln.text[1:]
		body := stripComment(raw)
		kStart := strings.IndexFunc(body, func(r rune) bool { return r != ' ' && r != '\t' })
		if kStart < 0 {
			d.pos++
			if d.pos < len(d.lines) && d.lines[d.pos].indent > indent {
				v, err := d.parseBlock(d.lines[d.pos].indent)
				if err != nil {
					return nil, err
				}
				seq = append(seq, v)
				continue
			}
			seq = append(seq, nil)
			continue
		}
		if colon := mappingColon(body); colon >= kStart {
			key := strings.Trim(body[kStart:colon], " \t")
			if !mapKeyRe.MatchString(key) {
				return nil, errAt(ln.no, fmt.Sprintf("invalid key %q", key))
			}
			v, err := d.parseMapInto(
				map[string]any{},
				indent+1+kStart,
				key,
				strings.Trim(stripComment(raw[colon+1:]), " \t"),
				ln.no,
			)
			if err != nil {
				return nil, err
			}
			seq = append(seq, v)
			continue
		}
		v, err := parseScalar(strings.Trim(body[kStart:], " \t"), ln.no)
		if err != nil {
			return nil, err
		}
		seq = append(seq, v)
		d.pos++
	}
	return seq, nil
}

func splitEntry(text string, no int) (string, string, error) {
	colon := mappingColon(text)
	if colon < 0 {
		return "", "", errAt(no, "expected key: value")
	}
	key := strings.Trim(text[:colon], " \t")
	if key == "<<" {
		return "", "", errAt(no, "merge keys are not supported")
	}
	if !mapKeyRe.MatchString(key) {
		return "", "", errAt(no, fmt.Sprintf("invalid key %q", key))
	}
	return key, strings.Trim(stripComment(text[colon+1:]), " \t"), nil
}

func parseScalar(s string, no int) (any, error) {
	if s == "" {
		return nil, nil
	}
	switch s[0] {
	case '\'':
		end := -1
		for i := 1; i < len(s); i++ {
			if s[i] != '\'' {
				continue
			}
			if i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			end = i
			break
		}
		if end < 0 {
			return nil, errAt(no, "unterminated quoted string")
		}
		if strings.Trim(s[end+1:], " \t") != "" {
			return nil, errAt(no, "unexpected text after quoted string")
		}
		return strings.ReplaceAll(s[1:end], "''", "'"), nil
	case '"':
		if !strings.HasSuffix(s, `"`) {
			return nil, errAt(no, "unterminated quoted string")
		}
		v, err := strconv.Unquote(s)
		if err != nil {
			return nil, errAt(no, "invalid quoted string")
		}
		return v, nil
	case '&':
		return nil, errAt(no, "anchors are not supported")
	case '*':
		return nil, errAt(no, "aliases are not supported")
	case '!':
		return nil, errAt(no, "tags are not supported")
	case '|', '>':
		return nil, errAt(no, "block scalars are not supported")
	case '[', '{':
		return nil, errAt(no, "flow collections are not supported")
	}
	switch s {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null", "~":
		return nil, nil
	}
	if plainIntRe.MatchString(s) {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, errAt(no, "invalid integer")
		}
		return v, nil
	}
	if jsonNumberRe.MatchString(s) {
		return json.Number(s), nil
	}
	return s, nil
}

// stripComment cuts a trailing comment: a `#` preceded by a space or tab,
// outside any quoted scalar. A quote opens a quoted scalar only at the
// start of the value, so `don't # note` keeps the apostrophe and drops
// the comment.
func stripComment(s string) string {
	start := 0
	for start < len(s) && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	if start >= len(s) {
		return s
	}
	if q := s[start]; q == '\'' || q == '"' {
		if end := closeQuote(s, start, q); end >= 0 {
			if cut := plainCutIndex(s, end+1); cut >= 0 {
				return s[:cut]
			}
		}
		return s
	}
	if cut := plainCutIndex(s, 1); cut >= 0 {
		return s[:cut]
	}
	return s
}

// plainCutIndex returns the index of the first comment `#` at or after
// from: a `#` preceded by a space or tab. -1 when the tail holds none.
func plainCutIndex(s string, from int) int {
	for i := from; i < len(s); i++ {
		if s[i] == '#' && (s[i-1] == ' ' || s[i-1] == '\t') {
			return i
		}
	}
	return -1
}

// closeQuote returns the index of the closing quote of the scalar opening
// at start. ” escapes a quote inside single quotes, \x escapes inside
// double quotes; -1 when the scalar never closes.
func closeQuote(s string, start int, q byte) int {
	for i := start + 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			if q == '"' {
				i++
			}
		case q:
			if q == '\'' && i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			return i
		}
	}
	return -1
}

func mappingColon(s string) int {
	var inSingle, inDouble bool
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '\\':
			if inDouble {
				i++
			}
		case ':':
			if !inSingle && !inDouble && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
				return i
			}
		}
	}
	return -1
}
