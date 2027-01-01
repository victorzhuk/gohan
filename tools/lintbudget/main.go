// Command lintbudget exercises the depguard boundary rules of .golangci.yml
// against a synthetic copy of the module layout. Every import line may carry
// a trailing `// want: denied <list>[, <list>]`; without it the import must
// be accepted.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

var (
	wantLineRE  = regexp.MustCompile(`^\s*(?:[A-Za-z_][\w.]*\s+)?"([^"]+)"\s*(?://\s*want:\s*(.*\S))?\s*$`)
	issueTextRE = regexp.MustCompile(`^import ['"]([^'"]+)['"] is not allowed from list ['"]([^'"]+)['"](?:: .*)?$`)
)

type lintReport struct {
	Issues []struct {
		FromLinter string `json:"FromLinter"`
		Text       string `json:"Text"`
		Pos        struct {
			Filename string `json:"Filename"`
		} `json:"Pos"`
	} `json:"Issues"`
	Error string `json:"Error"`
}

func main() {
	config := flag.String("config", ".golangci.yml", "path of the .golangci.yml to exercise")
	module := flag.String("module", "tools/lintbudget/testdata/module", "synthetic module layout to copy")
	lint := flag.String("lint", "golangci-lint", "golangci-lint binary to run")
	keep := flag.Bool("keep", false, "keep the temporary directory and print its path")
	flag.Parse()

	os.Exit(run(*config, *module, *lint, *keep))
}

func run(config, module, lint string, keep bool) int {
	tmp, err := os.MkdirTemp("", "lintbudget-")
	if err != nil {
		return fail("create temp dir: %v", err)
	}
	if keep {
		fmt.Printf("lintbudget: kept %s\n", tmp)
	} else {
		defer func() { _ = os.RemoveAll(tmp) }()
	}
	if err := os.CopyFS(tmp, os.DirFS(module)); err != nil {
		return fail("copy %s: %v", module, err)
	}
	absConfig, err := filepath.Abs(config)
	if err != nil {
		return fail("resolve config path: %v", err)
	}
	report := filepath.Join(tmp, "lint.json")
	cmd := exec.Command(lint, "run", "-c", absConfig,
		"--enable-only", "depguard",
		"--uniq-by-line=false",
		"--max-issues-per-linter", "0",
		"--max-same-issues", "0",
		"--output.json.path", report,
		"./...")
	cmd.Dir = tmp
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok || exitErr.ExitCode() < 0 || exitErr.ExitCode() > 1 {
			return fail("%s run: %v\n%s", lint, err, strings.TrimSpace(stderr.String()))
		}
	}
	data, err := os.ReadFile(report)
	if err != nil {
		return fail("read linter report: %v", err)
	}
	var found lintReport
	if err := json.Unmarshal(data, &found); err != nil {
		return fail("decode linter report: %v", err)
	}

	type wantKey struct{ file, imp string }
	got := map[wantKey][]string{}
	violations := 0
	note := func(format string, args ...any) {
		violations++
		fmt.Printf("lintbudget: "+format+"\n", args...)
	}
	if found.Error != "" {
		note("linter error: %s", found.Error)
	}
	for _, issue := range found.Issues {
		file := issueFile(tmp, filepath.Dir(absConfig), issue.Pos.Filename)
		if issue.FromLinter != "depguard" {
			note("%s: %s: %s", file, issue.FromLinter, issue.Text)
			continue
		}
		match := issueTextRE.FindStringSubmatch(issue.Text)
		if match == nil {
			note("%s: depguard: %s", file, issue.Text)
			continue
		}
		key := wantKey{file, match[1]}
		if !slices.Contains(got[key], match[2]) {
			got[key] = append(got[key], match[2])
		}
	}

	files, imports := 0, 0
	wants := map[wantKey][]string{}
	err = filepath.WalkDir(tmp, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == tmp {
				return nil
			}
			if _, statErr := os.Stat(filepath.Join(path, "go.mod")); statErr == nil {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		lines, count, scanErr := scanImports(path)
		if scanErr != nil {
			return scanErr
		}
		files++
		imports += count
		rel := relTo(tmp, path)
		for imp, raw := range lines {
			lists, ok := parseWant(raw)
			if !ok {
				note("%s: %s: malformed want %q", rel, imp, raw)
				continue
			}
			wants[wantKey{rel, imp}] = lists
		}
		return nil
	})
	if err != nil {
		return fail("walk module: %v", err)
	}

	checked := make([]wantKey, 0, len(wants)+len(got))
	for key := range wants {
		checked = append(checked, key)
	}
	for key := range got {
		if _, seen := wants[key]; !seen {
			checked = append(checked, key)
		}
	}
	sort.Slice(checked, func(i, j int) bool {
		if checked[i].file != checked[j].file {
			return checked[i].file < checked[j].file
		}
		return checked[i].imp < checked[j].imp
	})
	for _, key := range checked {
		expect, actual := sortedLists(wants[key]), sortedLists(got[key])
		if slices.Equal(expect, actual) {
			continue
		}
		note("%s: %s: want %s, got %s", key.file, key.imp, renderLists(expect), renderLists(actual))
	}

	fmt.Printf("lintbudget: %d files, %d imports checked, %d violations\n", files, imports, violations)
	if violations > 0 {
		return 1
	}
	return 0
}

func sortedLists(lists []string) []string {
	out := append([]string(nil), lists...)
	sort.Strings(out)
	return out
}

func renderLists(lists []string) string {
	if len(lists) == 0 {
		return "allowed"
	}
	return strings.Join(lists, ", ")
}

func parseWant(raw string) ([]string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, true
	}
	rest, ok := strings.CutPrefix(raw, "denied ")
	if !ok {
		return nil, false
	}
	var lists []string
	for _, part := range strings.Split(rest, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return nil, false
		}
		lists = append(lists, part)
	}
	return lists, true
}

func scanImports(path string) (map[string]string, int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = f.Close() }()
	wants := map[string]string{}
	count := 0
	scanner := bufio.NewScanner(f)
	inBlock := false
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		switch {
		case !inBlock && trimmed == "import (":
			inBlock = true
		case !inBlock && strings.HasPrefix(trimmed, "import "):
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "import "))
			if match := wantLineRE.FindStringSubmatch(rest); match != nil {
				wants[match[1]] = strings.TrimSpace(match[2])
				count++
			}
		case inBlock && trimmed == ")":
			inBlock = false
		case inBlock:
			if match := wantLineRE.FindStringSubmatch(line); match != nil {
				wants[match[1]] = strings.TrimSpace(match[2])
				count++
			}
		}
	}
	return wants, count, scanner.Err()
}

func relTo(base, path string) string {
	if rel, err := filepath.Rel(base, path); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(path)
}

// issueFile maps a linter-reported path onto the copied module: golangci-lint
// writes issue paths relative to the -c config file's directory.
func issueFile(base, configDir, filename string) string {
	candidates := []string{filename}
	if !filepath.IsAbs(filename) {
		candidates = append([]string{filepath.Join(configDir, filename), filepath.Join(base, filename)}, candidates...)
	}
	for _, candidate := range candidates {
		if !filepath.IsAbs(candidate) {
			continue
		}
		if rel, err := filepath.Rel(base, candidate); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(filename)
}

func fail(format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "lintbudget: "+format+"\n", args...)
	return 1
}
