package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTree materialises a module pair as two directory trees. The comparison
// runs on the trees themselves, so the break is constructed by editing the
// exported surface between the two, not by asserting on this tool's own
// output.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestDiffTrees(t *testing.T) {
	base := map[string]string{
		"go.mod":       "module example.com/m\n\ngo 1.27\n",
		"api.go":       "package m\n\ntype Store interface {\n\tGet(key string) (string, error)\n}\n\ntype Options struct {\n\tSize int\n}\n\ntype Client struct{}\n\nfunc New(opts Options) (*Store, error) { return nil, nil }\n\nfunc (c *Client) Flush(n int) error { return nil }\n\nconst MaxSize = 10\n",
		"util/util.go": "package util\n\nfunc Help() {}\n",
	}
	write := func(m map[string]string, name, body string) map[string]string {
		next := make(map[string]string, len(m)+1)
		for k, v := range m {
			next[k] = v
		}
		next[name] = body
		return next
	}

	drop := func(m map[string]string, name string) map[string]string {
		next := make(map[string]string, len(m)-1)
		for k, v := range m {
			if k != name {
				next[k] = v
			}
		}
		return next
	}

	cases := []struct {
		name string
		head map[string]string
		want []string
	}{
		{
			name: "identical surfaces",
			head: base,
		},
		{
			name: "additive growth",
			head: write(base, "extra.go", "package m\n\ntype Session struct{}\n\nfunc (s *Session) Ping() {}\n\nconst MinSize = 1\n"),
		},
		{
			name: "func signature changed",
			head: write(base, "api.go", strings.Replace(base["api.go"], "func New(opts Options)", "func New(size int, opts Options)", 1)),
			want: []string{"func New: changed from func(Options)(*Store, error) to func(int, Options)(*Store, error)"},
		},
		{
			name: "exported func removed",
			head: write(base, "api.go", strings.Replace(base["api.go"], "func New(opts Options) (*Store, error) { return nil, nil }\n\n", "", 1)),
			want: []string{"func New: removed"},
		},
		{
			name: "method removed from interface",
			head: write(base, "api.go", strings.Replace(base["api.go"], "\tGet(key string) (string, error)\n", "", 1)),
			want: []string{"type Store: changed from interface{Get func(string)(string, error)}"},
		},
		{
			name: "struct field type changed",
			head: write(base, "api.go", strings.Replace(base["api.go"], "Size int", "Size int64", 1)),
			want: []string{"type Options: changed from struct{Size int}"},
		},
		{
			name: "pointer-to-value-receiver-compatible",
			head: write(base, "api.go", strings.Replace(base["api.go"], "func (c *Client) Flush", "func (c Client) Flush", 1)),
		},
		{
			name: "parameter rename is compatible",
			head: write(base, "api.go", strings.Replace(base["api.go"], "func New(opts Options)", "func New(_ Options)", 1)),
		},
		{
			name: "method parameter rename is compatible",
			head: write(base, "api.go", strings.Replace(base["api.go"], "Flush(n int)", "Flush(ctx int)", 1)),
		},
		{
			name: "method signature still reported",
			head: write(base, "api.go", strings.Replace(base["api.go"], "Flush(n int) error", "Flush(n int64) error", 1)),
			want: []string{"method (*Client) Flush: changed from func(int)(error) to func(int64)(error)"},
		},
		{
			name: "arity change still reported",
			head: write(base, "api.go", strings.Replace(base["api.go"], "func New(opts Options)", "func New(opts Options, extra int)", 1)),
			want: []string{"func New: changed from func(Options)(*Store, error) to func(Options, int)(*Store, error)"},
		},
		{
			name: "port gains method",
			head: write(base, "api.go", strings.Replace(base["api.go"], "\tGet(key string) (string, error)\n", "\tGet(key string) (string, error)\n\tPut(key string, v string)\n", 1)),
			want: []string{"type Store: changed from interface{Get func(string)(string, error)}"},
		},
		{
			name: "package removed",
			head: drop(base, "util/util.go"),
			want: []string{"util: func Help: package removed"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			head := writeTree(t, tc.head)
			got, err := diffTrees(writeTree(t, base), head)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("diffTrees() = %v, want %d break(s) %v", got, len(tc.want), tc.want)
			}
			for i, want := range tc.want {
				if !strings.Contains(string(got[i]), want) {
					t.Errorf("break %q does not mention %q", got[i], want)
				}
			}
		})
	}

	t.Run("value-to-pointer-receiver-incompatible", func(t *testing.T) {
		valueBase := write(base, "api.go", strings.Replace(base["api.go"], "func (c *Client) Flush", "func (c Client) Flush", 1))
		got, err := diffTrees(writeTree(t, valueBase), writeTree(t, base))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !strings.Contains(string(got[0]), "method (Client) Flush: removed") {
			t.Fatalf("diffTrees() = %v, want method (Client) Flush: removed", got)
		}
	})
}

func TestDiffTreesUnexportedChangeCompatible(t *testing.T) {
	base := writeTree(t, map[string]string{
		"api.go": "package m\n\ntype Options struct {\n\tsize int\n\tSize int\n}\n",
	})
	head := writeTree(t, map[string]string{
		"api.go": "package m\n\ntype Options struct {\n\tsize int64\n\tSize int\n}\n",
	})
	got, err := diffTrees(base, head)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("unexported field change reported: %v", got)
	}
}

func TestDiffTreesExportedFieldIdentity(t *testing.T) {
	const base = "type Options struct { Value Box[int] }\n"
	tree := func(t *testing.T, importPath, declaration string) string {
		t.Helper()
		return writeTree(t, map[string]string{
			"go.mod":       "module example.com/m\n\ngo 1.27\n",
			"api.go":       "package m\n\nimport \"" + importPath + "\"\n\nvar _ dep.Value\n\ntype Box[T any] struct{ value T }\n\ntype count = int\n\n" + declaration,
			"a/dep/dep.go": "package dep\n\ntype Value struct{}\n",
			"b/dep/dep.go": "package dep\n\ntype Value struct{}\n",
		})
	}

	for _, tc := range []struct {
		name         string
		base, head   string
		changeImport bool
		wantBreak    bool
	}{
		{name: "generic argument changed", base: base, head: "type Options struct { Value Box[string] }\n", wantBreak: true},
		{name: "nested slice element changed", base: "type Options struct { Value map[string][]int }\n", head: "type Options struct { Value map[string][]string }\n", wantBreak: true},
		{name: "imported generic argument changed", base: "type Options struct { Value Box[dep.Value] }\n", head: "type Options struct { Value Box[dep.Value] }\n", changeImport: true, wantBreak: true},
		{name: "alias preserves identity", base: base, head: "type Options struct { Value Box[count] }\n"},
		{name: "additive keyed growth", base: base, head: "type Options struct { Value Box[int]; Name string }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const baseImport = "example.com/m/a/dep"
			headImport := baseImport
			if tc.changeImport {
				headImport = "example.com/m/b/dep"
			}
			got, err := diffTrees(tree(t, baseImport, tc.base), tree(t, headImport, tc.head))
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantBreak {
				if len(got) != 1 || !mentionsBreak(got, "type Options") {
					t.Fatalf("diffTrees() = %v, want one break for type Options", got)
				}
				if tc.changeImport && (!mentionsBreak(got, baseImport+".Value") || !mentionsBreak(got, headImport+".Value")) {
					t.Fatalf("diffTrees() = %v, want both imported type paths", got)
				}
			} else if len(got) != 0 {
				t.Fatalf("diffTrees() = %v, want no breaks", got)
			}
		})
	}
}

func TestReportBreaks(t *testing.T) {
	cases := []struct {
		name    string
		tag     string
		breaks  []breakage
		wantErr bool
	}{
		{"v0 break reported without failing", "v0.1.0", []breakage{"m: F: removed"}, false},
		{"adapter v0 break reported without failing", "adapter/otel/v0.2.0", []breakage{"m: F: removed"}, false},
		{"v1 break fails", "v1.0.0", []breakage{"m: F: removed"}, true},
		{"adapter v1 break fails", "adapter/otel/v1.0.0", []breakage{"m: F: removed"}, true},
		{"v0 compatible surface", "v0.1.0", nil, false},
		{"v1 compatible surface", "v1.0.0", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := captureStdout(t)
			err := reportBreaks("github.com/victorzhuk/gohan", tc.tag, tc.breaks)
			got := out()
			if (err != nil) != tc.wantErr {
				t.Fatalf("reportBreaks(%q) error = %v, wantErr %v", tc.tag, err, tc.wantErr)
			}
			for _, b := range tc.breaks {
				if !strings.Contains(got, string(b)) {
					t.Fatalf("break %q not reported:\n%s", b, got)
				}
			}
		})
	}
}

func captureStdout(t *testing.T) func() string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	var buf strings.Builder
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	return func() string {
		os.Stdout = old
		_ = w.Close()
		<-done
		return buf.String()
	}
}

func TestDumpPorts(t *testing.T) {
	// Port declares its methods out of alphabetical order and embeds Base,
	// whose Zeta must not leak into Port's line; hidden, Alias and Plain
	// exercise the unexported, alias and non-interface filters.
	dir := writeTree(t, map[string]string{
		"go.mod":     "module example.com/m\n\ngo 1.27\n",
		"api.go":     "package m\n\ntype Base interface {\n\tZeta()\n}\n\ntype Port interface {\n\tBeta()\n\tBase\n\tAlpha(n int) string\n}\n\ntype hidden interface {\n\tNope()\n}\n\ntype Alias = Port\n\ntype Plain struct{}\n\ntype Flow[T any] interface {\n\tRun(T) error\n}\n",
		"sub/sub.go": "package sub\n\ntype Other interface {\n\tGamma()\n}\n",
	})
	out := captureStdout(t)
	err := run([]string{"-dump-ports", "-dir", dir})
	got := out()
	if err != nil {
		t.Fatal(err)
	}
	want := "example.com/m\tBase\tZeta\tZeta()()\n" +
		"example.com/m\tFlow\tRun\tRun(T) (error)\n" +
		"example.com/m\tPort\tAlpha,Beta\tAlpha(int) (string);Beta()()\n" +
		"example.com/m/sub\tOther\tGamma\tGamma()()\n"
	if got != want {
		t.Fatalf("dump-ports printed:\n%q\nwant:\n%q", got, want)
	}
}

// TestGohanHandleAdditiveGrowth pins the handle carve-out at the strict
// threshold: the package-qualified gohan Conversation and Flow handles grow
// by additive completed methods only, every retained method must keep its
// signature and imported type identity, and a same-named interface in any
// other package stays a frozen port.
func TestGohanHandleAdditiveGrowth(t *testing.T) {
	const mod = "module github.com/victorzhuk/gohan\n\ngo 1.27\n"
	const foreign = "module example.com/m\n\ngo 1.27\n"

	t.Run("handle gains method is compatible", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod":      mod,
			"core/api.go": "package gohan\n\ntype Conversation interface {\n\tSend(text string) error\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod":      mod,
			"core/api.go": "package gohan\n\ntype Conversation interface {\n\tSend(text string) error\n\tReply(text string) (string, error)\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("additive method Reply on the gohan Conversation handle reported as breaking: %v", got)
		}
	})

	t.Run("generic Flow handle gains method is compatible", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod":      mod,
			"core/api.go": "package gohan\n\ntype Flow[In, Out any] interface {\n\tInvoke(in In) (Out, error)\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod":      mod,
			"core/api.go": "package gohan\n\ntype Flow[In, Out any] interface {\n\tInvoke(in In) (Out, error)\n\tComplete(in In) Out\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 0 {
			t.Fatalf("additive method Complete on the generic gohan Flow handle reported as breaking: %v", got)
		}
	})

	t.Run("handle loses method is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod":      mod,
			"core/api.go": "package gohan\n\ntype Conversation interface {\n\tSend(text string) error\n\tCancel() error\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod":      mod,
			"core/api.go": "package gohan\n\ntype Conversation interface {\n\tSend(text string) error\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !mentionsBreak(got, "type Conversation") || !mentionsBreak(got, "Cancel") {
			t.Fatalf("removed handle method Cancel not reported; got %v", got)
		}
	})

	t.Run("handle method parameter type change is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod":      mod,
			"core/api.go": "package gohan\n\ntype Conversation interface {\n\tSend(text string) error\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod":      mod,
			"core/api.go": "package gohan\n\ntype Conversation interface {\n\tSend(text int) error\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || !mentionsBreak(got, "type Conversation") {
			t.Fatalf("changed handle method Send not reported; got %v", got)
		}
	})

	t.Run("handle method imported type identity change is breaking", func(t *testing.T) {
		base := writeTree(t, map[string]string{
			"go.mod":       mod,
			"core/api.go":  "package gohan\n\nimport \"github.com/victorzhuk/gohan/a/dep\"\n\ntype Conversation interface {\n\tSend(e dep.Event) error\n}\n",
			"a/dep/dep.go": "package dep\n\ntype Event struct {\n\tID string\n}\n",
			"b/dep/dep.go": "package dep\n\ntype Event struct {\n\tID string\n}\n",
		})
		head := writeTree(t, map[string]string{
			"go.mod":       mod,
			"core/api.go":  "package gohan\n\nimport \"github.com/victorzhuk/gohan/b/dep\"\n\ntype Conversation interface {\n\tSend(e dep.Event) error\n}\n",
			"a/dep/dep.go": "package dep\n\ntype Event struct {\n\tID string\n}\n",
			"b/dep/dep.go": "package dep\n\ntype Event struct {\n\tID string\n}\n",
		})
		compileTree(t, base)
		compileTree(t, head)
		got, err := diffTrees(base, head)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Fatalf("retargeted imported parameter type on the handle reported %d break(s); want exactly one: %v", len(got), got)
		}
		if !mentionsBreak(got, "type Conversation") ||
			!mentionsBreak(got, "github.com/victorzhuk/gohan/a/dep.Event") ||
			!mentionsBreak(got, "github.com/victorzhuk/gohan/b/dep.Event") {
			t.Fatalf("break does not name the changed imported identity; got %v", got)
		}
	})

	for _, tc := range []struct {
		name, manifest, file string
	}{
		{name: "root interface gains method is breaking", manifest: mod, file: "api.go"},
		{name: "foreign interface gains method is breaking", manifest: foreign, file: "core/api.go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := writeTree(t, map[string]string{
				"go.mod": tc.manifest,
				tc.file:  "package gohan\n\ntype Conversation interface {\n\tPing() error\n}\n",
			})
			head := writeTree(t, map[string]string{
				"go.mod": tc.manifest,
				tc.file:  "package gohan\n\ntype Conversation interface {\n\tPing() error\n\tPong() error\n}\n",
			})
			compileTree(t, base)
			compileTree(t, head)
			got, err := diffTrees(base, head)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || !mentionsBreak(got, "type Conversation") {
				t.Fatalf("growth of the same-named non-handle interface not reported; got %v", got)
			}
		})
	}
}
