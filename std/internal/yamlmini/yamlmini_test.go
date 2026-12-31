package yamlmini

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestYamlmini(t *testing.T) {
	tests := []struct {
		name      string
		src       string
		want      []Entry
		wantLine  int
		wantError string
	}{
		{
			name: "two scalars",
			src:  "name: refund-dispute\nversion: 2\n",
			want: []Entry{
				{Key: "name", Value: "refund-dispute", Line: 1},
				{Key: "version", Value: "2", Line: 2},
			},
		},
		{
			name: "empty value",
			src:  "description:\n",
			want: []Entry{{Key: "description", Line: 1}},
		},
		{
			name: "inline list with spaces",
			src:  "required_tools: [create_refund, search]\n",
			want: []Entry{
				{Key: "required_tools", List: []string{"create_refund", "search"}, IsList: true, Line: 1},
			},
		},
		{
			name: "inline list without spaces",
			src:  "required_tools: [create_refund,search]\n",
			want: []Entry{
				{Key: "required_tools", List: []string{"create_refund", "search"}, IsList: true, Line: 1},
			},
		},
		{
			name: "empty inline list",
			src:  "required_tools: []\n",
			want: []Entry{
				{Key: "required_tools", List: []string{}, IsList: true, Line: 1},
			},
		},
		{
			name: "block list",
			src:  "required_tools:\n  - create_refund\n  - search\n",
			want: []Entry{
				{Key: "required_tools", List: []string{"create_refund", "search"}, IsList: true, Line: 1},
			},
		},
		{
			name: "block list then another key",
			src:  "required_tools:\n  - create_refund\nname: refund\n",
			want: []Entry{
				{Key: "required_tools", List: []string{"create_refund"}, IsList: true, Line: 1},
				{Key: "name", Value: "refund", Line: 3},
			},
		},
		{
			name: "duplicate keys returned twice",
			src:  "name: a\nname: b\n",
			want: []Entry{
				{Key: "name", Value: "a", Line: 1},
				{Key: "name", Value: "b", Line: 2},
			},
		},
		{
			name: "comment only input",
			src:  "# just a comment\n",
			want: nil,
		},
		{
			name: "empty and whitespace input",
			src:  "\n  \n",
			want: nil,
		},
		{
			name: "quoted-looking value kept verbatim",
			src:  "description: \"quoted\"\n",
			want: []Entry{{Key: "description", Value: "\"quoted\"", Line: 1}},
		},
		{
			name:      "nested mapping",
			src:       "key:\n  sub: v\n",
			wantLine:  2,
			wantError: "nested mapping not supported",
		},
		{
			name:      "unterminated inline list",
			src:       "required_tools: [create_refund\n",
			wantLine:  1,
			wantError: "unterminated inline list",
		},
		{
			name:      "malformed line",
			src:       "just text\n",
			wantLine:  1,
			wantError: "expected key: value",
		},
		{
			name:      "scalar under block-list key",
			src:       "required_tools:\n  - create_refund\n  bogus: 1\n",
			wantLine:  3,
			wantError: "expected list item",
		},
		{
			name:      "anchor value",
			src:       "name: &anchor refund\n",
			wantLine:  1,
			wantError: "unsupported yaml",
		},
		{
			name:      "tab indent",
			src:       "required_tools:\n\t- create_refund\n",
			wantLine:  2,
			wantError: "unsupported yaml",
		},
		{
			name:      "inline list trailing junk",
			src:       "required_tools: [a, b] junk\n",
			wantLine:  1,
			wantError: "text after inline list",
		},
		{
			name:      "inline list nested brackets",
			src:       "required_tools: [a, [b]]\n",
			wantLine:  1,
			wantError: "nested brackets not supported",
		},
		{
			name: "one space indent block list",
			src:  "required_tools:\n - create_refund\n - search\n",
			want: []Entry{
				{Key: "required_tools", List: []string{"create_refund", "search"}, IsList: true, Line: 1},
			},
		},
		{
			name: "three space indent block list",
			src:  "required_tools:\n   - create_refund\n   - search\n",
			want: []Entry{
				{Key: "required_tools", List: []string{"create_refund", "search"}, IsList: true, Line: 1},
			},
		},
		{
			name: "zero indent block list",
			src:  "required_tools:\n- create_refund\n- search\nname: refund\n",
			want: []Entry{
				{Key: "required_tools", List: []string{"create_refund", "search"}, IsList: true, Line: 1},
				{Key: "name", Value: "refund", Line: 4},
			},
		},
		{
			name: "zero indent list of colon scalars",
			src:  "required_tools:\n- http://example.com\n- key:value\n",
			want: []Entry{
				{Key: "required_tools", List: []string{"http://example.com", "key:value"}, IsList: true, Line: 1},
			},
		},
		{
			name: "crlf line endings",
			src:  "name: refund\r\nrequired_tools:\r\n  - a\r\n  - b\r\n",
			want: []Entry{
				{Key: "name", Value: "refund", Line: 1},
				{Key: "required_tools", List: []string{"a", "b"}, IsList: true, Line: 2},
			},
		},
		{
			name:      "key colon without whitespace",
			src:       "name:refund\n",
			wantLine:  1,
			wantError: "expected key: value",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Parse([]byte(tt.src))
			if tt.wantError != "" {
				if err == nil {
					t.Fatalf("Parse() error = nil, want %q", tt.wantError)
				}
				want := fmt.Sprintf("yamlmini: line %d: %s", tt.wantLine, tt.wantError)
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("Parse() error = %q, want containing %q", err.Error(), want)
				}
				return
			}
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Parse() = %+v, want %+v", got, tt.want)
			}
		})
	}
}
