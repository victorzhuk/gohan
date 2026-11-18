// Command apigencheck compares the committed generated HTTP API server with
// a fresh generation from the OpenAPI document. It regenerates
// adapter/httpapi/gen in an isolated temporary directory with the pinned
// ogen release, compares the file sets and bytes and fails on an empty
// tree or any missing, unexpected or divergent file, naming each added or
// removed route when the trees diverge. It reads the repository and writes
// only to its temporary directory.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	ogenModule      = "github.com/ogen-go/ogen/cmd/ogen@v1.25.0"
	stderrTailLimit = 2000
)

func main() {
	spec := flag.String("spec", "api/gohan.yaml", "OpenAPI document to regenerate from")
	gen := flag.String("gen", "adapter/httpapi/gen", "committed generated server tree")
	timeout := flag.Duration("timeout", 300*time.Second, "generation time limit")
	flag.Parse()

	if err := run(*spec, *gen, *timeout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(spec, gen string, timeout time.Duration) error {
	if _, err := os.ReadFile(spec); err != nil {
		return fmt.Errorf("apigencheck: missing document %s", spec)
	}
	absSpec, err := filepath.Abs(spec)
	if err != nil {
		return fmt.Errorf("apigencheck: resolve document: %w", err)
	}
	tmp, err := os.MkdirTemp("", "apigencheck-")
	if err != nil {
		return fmt.Errorf("apigencheck: create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	if err := generate(tmp, absSpec, timeout); err != nil {
		return err
	}
	return compareTrees(gen, filepath.Join(tmp, "gen"))
}

// generate runs the pinned ogen release under tmp with the flags the
// committed tree was built from, capturing the child output for the failure
// report.
func generate(tmp, absSpec string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	var output bytes.Buffer
	cmd := exec.CommandContext(ctx, "go", "run", "-p", "2", ogenModule,
		"--target", filepath.Join(tmp, "gen"),
		"--package", "gen",
		"--clean", absSpec,
	)
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(output.String())
		if detail == "" {
			detail = err.Error()
		}
		return fmt.Errorf("apigencheck: generation failed: %s", tail(detail))
	}
	return nil
}

// tail keeps the last stderrTailLimit bytes of s, trimmed back to a rune
// boundary.
func tail(s string) string {
	if len(s) <= stderrTailLimit {
		return s
	}
	s = s[len(s)-stderrTailLimit:]
	for len(s) > 0 && (s[0]&0xC0) == 0x80 {
		s = s[1:]
	}
	return s
}

// collectGoFiles maps the *.go files under root, keyed by slash-separated
// paths relative to root, to their bytes. A missing root yields an empty
// map.
func collectGoFiles(root string) (map[string][]byte, error) {
	files := make(map[string][]byte)
	if _, err := os.Stat(root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return files, nil
		}
		return nil, err
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// compareTrees returns one failure line per generated file missing from,
// unexpected in or divergent between the committed tree and the fresh one.
// When anything differs, one line per route added or removed across the
// router files precedes those file lines. An empty tree on either side
// fails on its own.
func compareTrees(committed, generated string) error {
	want, err := collectGoFiles(committed)
	if err != nil {
		return fmt.Errorf("apigencheck: read %s: %w", committed, err)
	}
	got, err := collectGoFiles(generated)
	if err != nil {
		return fmt.Errorf("apigencheck: read %s: %w", generated, err)
	}
	if len(want) == 0 {
		return fmt.Errorf("apigencheck: empty tree: %s holds no .go files", committed)
	}
	if len(got) == 0 {
		return fmt.Errorf("apigencheck: empty tree: %s holds no .go files", generated)
	}

	paths := make([]string, 0, len(want)+len(got))
	seen := make(map[string]bool, len(want)+len(got))
	for p := range want {
		paths = append(paths, p)
		seen[p] = true
	}
	for p := range got {
		if !seen[p] {
			paths = append(paths, p)
			seen[p] = true
		}
	}
	sort.Strings(paths)

	var files []error
	differ := false
	for _, p := range paths {
		a, inCommitted := want[p]
		b, inGenerated := got[p]
		switch {
		case !inGenerated:
			files = append(files, fmt.Errorf("apigencheck: missing generated file: %s", p))
			differ = true
		case !inCommitted:
			files = append(files, fmt.Errorf("apigencheck: unexpected generated file: %s", p))
			differ = true
		case !bytes.Equal(a, b):
			files = append(files, fmt.Errorf("apigencheck: divergent generated file: %s", p))
			differ = true
		}
	}
	var errs []error
	if differ {
		errs = routeErrors(routeSet(want), routeSet(got))
	}
	return errors.Join(append(errs, files...)...)
}

// routeSet collects the quoted path literals of the router files, from case
// labels and bare "/..." literals alike, as a set.
func routeSet(files map[string][]byte) map[string]bool {
	routes := make(map[string]bool)
	for name, data := range files {
		if !strings.Contains(filepath.Base(name), "router") {
			continue
		}
		for _, line := range splitLines(data) {
			for _, lit := range quotedLiterals(line) {
				if strings.HasPrefix(lit, "/") {
					routes[lit] = true
				}
			}
		}
	}
	return routes
}

// routeErrors names every route present on one side of the comparison and
// absent from the other, sorted, so a regenerated router names what moved.
func routeErrors(committed, generated map[string]bool) []error {
	var routes []string
	for r := range committed {
		if !generated[r] {
			routes = append(routes, r)
		}
	}
	for r := range generated {
		if !committed[r] {
			routes = append(routes, r)
		}
	}
	sort.Strings(routes)
	errs := make([]error, 0, len(routes))
	for _, r := range routes {
		errs = append(errs, fmt.Errorf("apigencheck: divergent route: %s", r))
	}
	return errs
}

// quotedLiterals returns the double-quoted strings on the line, skipping
// backslash escapes.
func quotedLiterals(line string) []string {
	var lits []string
	for i := 0; i < len(line); i++ {
		if line[i] != '"' {
			continue
		}
		j := i + 1
		for ; j < len(line); j++ {
			if line[j] == '\\' {
				j++
				continue
			}
			if line[j] == '"' {
				break
			}
		}
		if j >= len(line) {
			break
		}
		lits = append(lits, line[i+1:j])
		i = j
	}
	return lits
}

func splitLines(b []byte) []string {
	return strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
}
