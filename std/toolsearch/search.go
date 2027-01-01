// Package toolsearch provides the deferred-tool discovery loop: the
// search_tools meta-tool, the per-turn filter that keeps undiscovered
// deferred tools out of the assembled set, and the activation state that
// rides in the run's checkpoint.
package toolsearch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/outputs"
)

// SearchToolsName is the harness-reserved name of the discovery meta-tool.
const SearchToolsName = "search_tools"

type searchArgs struct {
	Query string `json:"query" desc:"substring matched against deferred tool names and descriptions"`
}

type searchMatch struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// NewSearchTools builds the search_tools meta-tool: ReadOnly, matching the
// query against the deferred specs the registry reports. A discovered
// definition carries name and description only; the tool's schema stays
// with its spec until activation.
func NewSearchTools(registry func() []types.ToolSpec) (types.Tool, error) {
	if registry == nil {
		return nil, errors.New("search_tools requires a non-nil registry")
	}
	return gohan.NewTool(SearchToolsName,
		"Search deferred tools by query and return their names and descriptions",
		func(ctx context.Context, args searchArgs) (string, error) {
			var out []searchMatch
			for _, spec := range registry() {
				if spec.Deferred && matches(spec, args.Query) {
					out = append(out, searchMatch{Name: spec.Name, Description: spec.Description})
				}
			}
			return capSearchOutput(out, outputs.DefaultMaxOutput)
		},
		gohan.WithEffect(types.ReadOnly))
}

// capSearchOutput renders the matches within max bytes as valid UTF-8 JSON.
// When the full encoding does not fit, it keeps whole matches and shortens a
// match description with an inline truncation marker before the closing bracket.
func capSearchOutput(matches []searchMatch, max int) (string, error) {
	if max <= 0 {
		encoded, err := json.Marshal(matches)
		if err != nil {
			return "", err
		}
		return string(encoded), nil
	}
	if max < len("[]") {
		return "[]", nil
	}
	if matches == nil {
		if max >= len("null") {
			return "null", nil
		}
		return "[]", nil
	}
	const marker = "\n[search_tools truncated]"

	out := make([]byte, 0, max)
	out = append(out, '[')
	lastStart := -1
	lastHadSep := false
	var lastMatch searchMatch
	for _, match := range matches {
		sep := 0
		if len(out) > 1 {
			sep = 1
		}
		available := max - len(out) - sep - 1
		if available >= len("{}") {
			chunk, err := json.Marshal(match)
			if err != nil {
				return "", err
			}
			if len(chunk) <= available {
				lastStart = len(out)
				lastHadSep = sep == 1
				if sep == 1 {
					out = append(out, ',')
				}
				out = append(out, chunk...)
				lastMatch = match
				continue
			}
			partial, ok := truncateMatch(match, marker, available)
			if ok {
				if sep == 1 {
					out = append(out, ',')
				}
				out = append(out, partial...)
				break
			}
		}
		if lastStart >= 0 {
			lastSep := 0
			if lastHadSep {
				lastSep = 1
			}
			lastAvailable := max - lastStart - lastSep - 1
			if partial, ok := truncateMatch(lastMatch, marker, lastAvailable); ok {
				out = out[:lastStart]
				if lastSep == 1 {
					out = append(out, ',')
				}
				out = append(out, partial...)
				break
			}
		}
		return "", errors.New("search_tools output exceeds the size limit")
	}
	out = append(out, ']')
	return string(out), nil
}

// truncateMatch encodes match with its description shortened to a rune prefix
// plus marker, within max bytes.
func truncateMatch(match searchMatch, marker string, max int) ([]byte, bool) {
	runes := []rune(match.Description)
	encode := func(n int) ([]byte, error) {
		return json.Marshal(searchMatch{
			Name:        match.Name,
			Description: string(runes[:n]) + marker,
		})
	}
	best, err := encode(0)
	if err != nil || len(best) > max {
		return nil, false
	}
	lo, hi := 1, len(runes)
	for lo <= hi {
		mid := lo + (hi-lo)/2
		encoded, err := encode(mid)
		if err != nil || len(encoded) > max {
			hi = mid - 1
			continue
		}
		best = encoded
		lo = mid + 1
	}
	return best, true
}

func matches(spec types.ToolSpec, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return false
	}
	haystack := strings.ToLower(spec.Name + " " + spec.Description)
	return strings.Contains(haystack, q)
}
