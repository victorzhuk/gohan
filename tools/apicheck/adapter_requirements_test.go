package main

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// adapterModules lists the seven adapter modules by name. Each module pins
// its expected published root module version; the test fails when a manifest
// drifts back to an unpublished or retired version.
var adapterModules = []string{"adkgo", "anthropic", "docker", "eino", "openai", "otel", "postgres"}

var (
	requireLineRe = regexp.MustCompile(`^\s*(?:require\s+)?github\.com/victorzhuk/gohan (v\S+)$`)
	replaceRe     = regexp.MustCompile(`^\s*replace\s`)
)

// expectedRootVersions is the published root version each adapter module
// must pin. openai and anthropic reference contract constants introduced
// after v0.4.1, so they pin v0.4.2; postgres needs the erasure symbols
// published in v0.4.3, so it pins v0.4.5; the rest keep v0.4.1.
var expectedRootVersions = map[string]string{
	"adkgo":     "v0.4.1",
	"anthropic": "v0.4.2",
	"docker":    "v0.4.1",
	"eino":      "v0.4.1",
	"openai":    "v0.4.2",
	"otel":      "v0.4.1",
	"postgres":  "v0.4.5",
}

func TestAdapterPublishedRequirements(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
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
