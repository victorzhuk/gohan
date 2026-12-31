package yamlmini

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestDecode(t *testing.T) {
	tests := []struct {
		name     string
		src      string
		want     any
		wantLine int // 0 means Decode must succeed
	}{
		{
			name: "nested mapping",
			src: `name: gohan
spec:
  replicas: 3
  labels:
    tier: web
`,
			want: map[string]any{
				"name": "gohan",
				"spec": map[string]any{
					"replicas": int64(3),
					"labels":   map[string]any{"tier": "web"},
				},
			},
		},
		{
			name: "sequence of scalars",
			src: `items:
  - one
  - 2
  - true
`,
			want: map[string]any{
				"items": []any{"one", int64(2), true},
			},
		},
		{
			name: "sequence of mappings",
			src: `ports:
  - name: http
    port: 80
  - name: https
    port: 443
`,
			want: map[string]any{
				"ports": []any{
					map[string]any{"name": "http", "port": int64(80)},
					map[string]any{"name": "https", "port": int64(443)},
				},
			},
		},
		{
			name: "root sequence",
			src:  "- a\n- b\n",
			want: []any{"a", "b"},
		},
		{
			name: "quoted escapes",
			src: `a: "line\nbreak"
b: 'it''s'
c: "tab\tstop"
d: 'plain \n stays'
`,
			want: map[string]any{
				"a": "line\nbreak",
				"b": "it's",
				"c": "tab\tstop",
				"d": `plain \n stays`,
			},
		},
		{
			name: "ints bools nil",
			src: `i: -7
j: 0
t: true
f: false
n: null
w: ~
e:
`,
			want: map[string]any{
				"i": int64(-7),
				"j": int64(0),
				"t": true,
				"f": false,
				"n": nil,
				"w": nil,
				"e": nil,
			},
		},
		{
			name: "json numbers and numeric-looking strings",
			src: `ratio: 0.5
big: 1e3
precise: 1.0
tiny: 1E-2
plus: +1.5
dot: .5
grouped: 1_000
negzero: -0
lead: 01
neglead: -01
dotinf: .inf
`,
			want: map[string]any{
				"ratio":   json.Number("0.5"),
				"big":     json.Number("1e3"),
				"precise": json.Number("1.0"),
				"tiny":    json.Number("1E-2"),
				"plus":    "+1.5",
				"dot":     ".5",
				"grouped": "1_000",
				"negzero": int64(0),
				"lead":    "01",
				"neglead": "-01",
				"dotinf":  ".inf",
			},
		},
		{
			name: "trailing comments",
			src: `a: 1 # note
# full line
b: text # cut
c: "keep # inside"
d: 'sq # too'
`,
			want: map[string]any{
				"a": int64(1),
				"b": "text",
				"c": "keep # inside",
				"d": "sq # too",
			},
		},
		{
			name: "quoted hash in sequence mapping",
			src: `items:
  - name: "a # b" # note
`,
			want: map[string]any{
				"items": []any{
					map[string]any{"name": "a # b"},
				},
			},
		},
		{
			name: "escaped quote and colon in sequence item",
			src: `labels:
  - "\":"
`,
			want: map[string]any{
				"labels": []any{"\":"},
			},
		},
		{
			name: "apostrophe in plain scalar",
			src:  "note: don't # note\n",
			want: map[string]any{"note": "don't"},
		},
		{
			name: "empty document",
			src:  "",
			want: nil,
		},
		{
			name: "comments only",
			src:  "# one\n# two\n",
			want: nil,
		},
		{
			name:     "tab in indentation",
			src:      "\ta: 1",
			wantLine: 1,
		},
		{
			name:     "anchor",
			src:      "a: &x val",
			wantLine: 1,
		},
		{
			name:     "alias",
			src:      "a: *x",
			wantLine: 1,
		},
		{
			name:     "tag",
			src:      "a: !!str v",
			wantLine: 1,
		},
		{
			name:     "block literal scalar",
			src:      "a: |\n  text\n",
			wantLine: 1,
		},
		{
			name:     "block folded scalar",
			src:      "a: >\n  text\n",
			wantLine: 1,
		},
		{
			name:     "flow sequence",
			src:      "a: [1, 2]",
			wantLine: 1,
		},
		{
			name:     "flow mapping",
			src:      "a: {b: 1}",
			wantLine: 1,
		},
		{
			name:     "merge key",
			src:      "<<: *base",
			wantLine: 1,
		},
		{
			name:     "second document",
			src:      "---\na: 1\n---\nb: 2\n",
			wantLine: 3,
		},
		{
			name:     "document end marker",
			src:      "---\na: 1\n...\n",
			wantLine: 3,
		},
		{
			name:     "duplicate key",
			src:      "a: 1\nb: 2\na: 3\n",
			wantLine: 3,
		},
		{
			name:     "unterminated single quote",
			src:      "a: 'oops",
			wantLine: 1,
		},
		{
			name:     "unterminated double quote",
			src:      `a: "oops`,
			wantLine: 1,
		},
		{
			name:     "invalid key",
			src:      "a b: 1",
			wantLine: 1,
		},
		{
			name:     "deeper sibling line",
			src:      "a: 1\n  b: 2\n",
			wantLine: 2,
		},
		{
			name:     "indent matches no open block",
			src:      "a:\n    b: 1\n  c: 2\n",
			wantLine: 3,
		},
		{
			name:     "expected list item",
			src:      "- a\nb: 1\n",
			wantLine: 2,
		},
		{
			name:     "key colon without whitespace",
			src:      "a:b\n",
			wantLine: 1,
		},
		{
			name: "colon without whitespace stays scalar in sequence",
			src: `items:
  - http://example.com
  - key:value
  - a:b c
  - note: value
`,
			want: map[string]any{
				"items": []any{
					"http://example.com",
					"key:value",
					"a:b c",
					map[string]any{"note": "value"},
				},
			},
		},
		{
			name: "zero indent sequence under map key",
			src: `items:
- one
- two
other: 3
`,
			want: map[string]any{
				"items": []any{"one", "two"},
				"other": int64(3),
			},
		},
		{
			name: "zero indent sequence in nested mapping",
			src: `spec:
  items:
  - a
  - b
  name: x
`,
			want: map[string]any{
				"spec": map[string]any{
					"items": []any{"a", "b"},
					"name":  "x",
				},
			},
		},
		{
			name: "zero indent sequence of mappings",
			src: `items:
- key:
  - a
  other: b
`,
			want: map[string]any{
				"items": []any{
					map[string]any{
						"key":   []any{"a"},
						"other": "b",
					},
				},
			},
		},
		{
			name: "crlf line endings",
			src:  "name: x\r\nitems:\r\n- a\r\n- b\r\n",
			want: map[string]any{
				"name":  "x",
				"items": []any{"a", "b"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Decode([]byte(tt.src))
			if tt.wantLine != 0 {
				if err == nil {
					t.Fatalf("Decode() error = nil, want error at line %d", tt.wantLine)
				}
				if !strings.Contains(err.Error(), fmt.Sprintf("line %d", tt.wantLine)) {
					t.Fatalf("Decode() error = %q, want line %d named", err.Error(), tt.wantLine)
				}
				parts := strings.SplitN(err.Error(), ": ", 3)
				if len(parts) != 3 || parts[2] == "" {
					t.Fatalf("Decode() error = %q, want non-empty reason", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("Decode() error = %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Decode() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestDecodeNestedParseRejects(t *testing.T) {
	src := []byte("spec:\n  replicas: 3\n")
	if _, err := Parse(src); err == nil {
		t.Fatal("Parse() error = nil, want nested mapping rejected")
	}
	got, err := Decode(src)
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	want := map[string]any{"spec": map[string]any{"replicas": int64(3)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Decode() = %+v, want %+v", got, want)
	}
}

func TestDecodeDepthCap(t *testing.T) {
	nested := func(depth int) []byte {
		var b strings.Builder
		for i := range depth {
			b.WriteString(strings.Repeat("  ", i))
			fmt.Fprintf(&b, "key%d:\n", i)
		}
		b.WriteString(strings.Repeat("  ", depth))
		b.WriteString("leaf: 1\n")
		return []byte(b.String())
	}
	// depth keys open depth+1 container levels: the root block plus one
	// block per key value, so 63 keys sit at the 64-level cap.
	if _, err := Decode(nested(63)); err != nil {
		t.Fatalf("Decode(63 deep) error = %v, want success", err)
	}
	_, err := Decode(nested(64))
	if !errors.Is(err, ErrDepthExceeded) {
		t.Fatalf("Decode(65 deep) error = %v, want ErrDepthExceeded", err)
	}
	if !strings.Contains(err.Error(), "line ") {
		t.Errorf("error = %q, want a line named", err.Error())
	}
}
