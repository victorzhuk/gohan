package main

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

var (
	requireLineRe = regexp.MustCompile(`^\s*(?:require\s+)?github\.com/victorzhuk/gohan (v\S+)$`)
	replaceRe     = regexp.MustCompile(`^\s*replace\s`)
)

var expectedRootVersions = map[string]string{
	"adkgo":       "v0.4.6",
	"agui":        "v0.4.1",
	"anthropic":   "v0.4.6",
	"cel":         "v0.4.1",
	"docker":      "v0.4.1",
	"e2b":         "v0.2.0",
	"eino":        "v0.4.6",
	"httpapi":     "v0.4.1",
	"jev":         "v0.4.1",
	"langfuse":    "v0.4.1",
	"lispico":     "v0.4.1",
	"mcp":         "v0.4.1",
	"openai":      "v0.4.6",
	"openfeature": "v0.4.1",
	"otel":        "v0.4.1",
	"postgres":    "v0.4.8",
	"redis":       "v0.4.1",
}

func goWorkAdapters(t *testing.T, root string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	inBlock := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		switch {
		case inBlock && trimmed == ")":
			inBlock = false
		case strings.HasPrefix(trimmed, "use"):
			rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "use"))
			if rest == "(" {
				inBlock = true
				continue
			}
			for _, u := range strings.Fields(rest) {
				if base, ok := strings.CutPrefix(strings.TrimPrefix(u, "./"), "adapter/"); ok && base != "" && !strings.Contains(base, "/") {
					out = append(out, base)
				}
			}
		case inBlock:
			if base, ok := strings.CutPrefix(strings.TrimPrefix(trimmed, "./"), "adapter/"); ok && base != "" && !strings.Contains(base, "/") {
				out = append(out, base)
			}
		}
	}
	sort.Strings(out)
	return out
}

func TestAdapterPublishedRequirements(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	adapterModules := goWorkAdapters(t, root)
	if len(adapterModules) == 0 {
		t.Fatal("go.work declares no adapter modules")
	}
	entries, err := os.ReadDir(filepath.Join(root, "adapter"))
	if err != nil {
		t.Fatal(err)
	}
	var disk []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, "adapter", e.Name(), "go.mod")); err == nil {
			disk = append(disk, e.Name())
		}
	}
	sort.Strings(disk)
	if !slices.Equal(adapterModules, disk) {
		t.Fatalf("go.work adapters %v != adapter/ modules %v", adapterModules, disk)
	}
	for _, mod := range adapterModules {
		t.Run(mod, func(t *testing.T) {
			dir := filepath.Join(root, "adapter", mod)

			gomod, err := os.Open(filepath.Join(dir, "go.mod"))
			if err != nil {
				t.Fatal(err)
			}
			var (
				scanner   = bufio.NewScanner(gomod)
				required  string
				hasReplac bool
			)
			for scanner.Scan() {
				line := scanner.Text()
				if m := requireLineRe.FindStringSubmatch(line); m != nil {
					required = m[1]
				}
				if replaceRe.MatchString(line) {
					hasReplac = true
				}
			}
			if err := scanner.Err(); err != nil {
				t.Fatal(err)
			}
			if err := gomod.Close(); err != nil {
				t.Errorf("close go.mod: %v", err)
			}

			want, ok := expectedRootVersions[mod]
			if !ok {
				t.Fatalf("no expected root version for %s", mod)
			}
			if required != want {
				t.Errorf("go.mod requires github.com/victorzhuk/gohan %s, want %s", required, want)
			}
			if hasReplac {
				t.Errorf("go.mod contains a replace directive")
			}

			gosum, err := os.Open(filepath.Join(dir, "go.sum"))
			if err != nil {
				t.Fatal(err)
			}
			scanner = bufio.NewScanner(gosum)
			goSumEntry := "github.com/victorzhuk/gohan " + want + " h1:"
			var sumFound bool
			for scanner.Scan() {
				if strings.HasPrefix(scanner.Text(), goSumEntry) {
					sumFound = true
				}
			}
			if err := scanner.Err(); err != nil {
				t.Fatal(err)
			}
			if err := gosum.Close(); err != nil {
				t.Errorf("close go.sum: %v", err)
			}

			if !sumFound {
				t.Errorf("go.sum lacks %q entry", goSumEntry)
			}
		})
	}
}
