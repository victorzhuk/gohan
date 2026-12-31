// Package yamlmini parses the restricted YAML frontmatter subset shared by
// skill manifests: flat `key: value` scalars, inline `key: [a, b]` lists and
// block `key:` + `- item` lists. Nested mappings, anchors, aliases, block
// scalars and tab indentation are rejected with a line-named error. The
// subset has no quoting semantics: a value is the literal bytes after
// `key: ` with surrounding ASCII spaces trimmed, so `description: "quoted"`
// keeps the quote bytes.
package yamlmini

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
)

// Entry is one parsed frontmatter line: a scalar or a string list.
type Entry struct {
	Key    string
	Value  string
	List   []string
	IsList bool
	Line   int // 1-based source line
}

// Parse reads the restricted subset. Keys are not validated here; consumers
// own grammar such as allowed key names, duplicates and required keys.
func Parse(src []byte) ([]Entry, error) {
	src = bytes.ReplaceAll(src, []byte("\r"), nil)
	const (
		modeTop = iota
		modePending
		modeList
	)
	var (
		entries    []Entry
		mode       = modeTop
		itemIndent int
		cur        = -1
	)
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
		if tab {
			return nil, errAt(no, "unsupported yaml")
		}
		trimmed := raw[j:]
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if mode == modePending {
			if isItemLine(trimmed) {
				mode = modeList
				itemIndent = j
				entries[cur].IsList = true
				entries[cur].List = append(entries[cur].List, itemText(trimmed))
				continue
			}
			if j > 0 {
				if keyRe.MatchString(trimmed) {
					return nil, errAt(no, "nested mapping not supported")
				}
				return nil, errAt(no, "expected list item")
			}
		}
		if mode == modeList {
			if isItemLine(trimmed) && j == itemIndent {
				entries[cur].List = append(entries[cur].List, itemText(trimmed))
				continue
			}
			if j > 0 {
				return nil, errAt(no, "expected list item")
			}
			mode = modeTop
		}
		if j > 0 {
			return nil, errAt(no, "expected key: value")
		}
		if isItemLine(trimmed) {
			return nil, errAt(no, "expected key: value")
		}
		if hasMarker(trimmed) {
			return nil, errAt(no, "unsupported yaml")
		}
		m := keyRe.FindStringSubmatch(trimmed)
		if m == nil {
			return nil, errAt(no, "expected key: value")
		}
		key, value := m[1], strings.Trim(m[2], " \t")
		switch {
		case strings.HasPrefix(value, "["):
			items, err := parseInline(value, no)
			if err != nil {
				return nil, err
			}
			entries = append(entries, Entry{Key: key, List: items, IsList: true, Line: no})
			mode = modeTop
		case value == "":
			entries = append(entries, Entry{Key: key, Line: no})
			mode = modePending
			cur = len(entries) - 1
		case hasMarker(value):
			return nil, errAt(no, "unsupported yaml")
		default:
			entries = append(entries, Entry{Key: key, Value: value, Line: no})
			mode = modeTop
		}
	}
	return entries, nil
}

var keyRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*):([ \t].*)?$`)

func isItemLine(s string) bool {
	return s == "-" || strings.HasPrefix(s, "- ")
}

func itemText(s string) string {
	return strings.Trim(strings.TrimPrefix(s, "-"), " ")
}

func hasMarker(s string) bool {
	return strings.HasPrefix(s, "&") || strings.HasPrefix(s, "*") ||
		strings.HasPrefix(s, "|") || strings.HasPrefix(s, ">")
}

// parseInline reads one ` [a, b] ` list. The closing bracket must end the
// value and the items must be plain scalars: trailing bytes and nested
// brackets would silently reshape the list, so both are refused.
func parseInline(value string, line int) ([]string, error) {
	end := strings.IndexByte(value, ']')
	if end < 0 {
		return nil, errAt(line, "unterminated inline list")
	}
	inner := value[1:end]
	if strings.ContainsAny(inner, "[]") {
		return nil, errAt(line, "nested brackets not supported")
	}
	if tail := strings.Trim(value[end+1:], " \t"); tail != "" {
		return nil, errAt(line, "text after inline list")
	}
	if inner == "" {
		return []string{}, nil
	}
	parts := strings.Split(inner, ",")
	items := make([]string, 0, len(parts))
	for _, p := range parts {
		items = append(items, strings.Trim(p, " "))
	}
	return items, nil
}

func errAt(line int, reason string) error {
	return fmt.Errorf("yamlmini: line %d: %s", line, reason)
}
