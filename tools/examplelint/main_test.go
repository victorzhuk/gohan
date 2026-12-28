package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fixtureRoot = "testdata/inventory"

func runFixture(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	if err := checkImports(fixtureRoot, &out); err == nil {
		t.Fatal("fixture inventory is expected to fail, got a clean run")
	}
	return out.String()
}

func inventoryNames(t *testing.T, out string) []string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if list, ok := strings.CutPrefix(line, "examples: "); ok {
			return strings.Split(list, ", ")
		}
	}
	t.Fatalf("no inventory line in output:\n%s", out)
	return nil
}

func wantLine(file, importPath, reason string) string {
	return fmt.Sprintf("%s: import %q: %s", filepath.Join(fixtureRoot, file), importPath, reason)
}

func TestExampleImportsOwnPackage(t *testing.T) {
	out := runFixture(t)
	if strings.Contains(out, filepath.Join(fixtureRoot, "alpha")+string(filepath.Separator)) {
		t.Fatalf("own subpackage import flagged:\n%s", out)
	}
	if !slices.Contains(inventoryNames(t, out), "alpha") {
		t.Fatalf("alpha not discovered:\n%s", out)
	}
}

func TestExampleImportsSharedTestHelpers(t *testing.T) {
	out := runFixture(t)
	if strings.Contains(out, filepath.Join(fixtureRoot, "beta")+string(filepath.Separator)) {
		t.Fatalf("shared testinfra import flagged:\n%s", out)
	}
	if !slices.Contains(inventoryNames(t, out), "beta") {
		t.Fatalf("beta not discovered:\n%s", out)
	}
}

func TestExampleImportsSibling(t *testing.T) {
	out := runFixture(t)
	want := wantLine(filepath.Join("gamma", "main.go"),
		"github.com/victorzhuk/gohan/examples/alpha",
		"sibling example package")
	if !strings.Contains(out, want) {
		t.Fatalf("sibling import not flagged, want line:\n%s\ngot:\n%s", want, out)
	}
}

func TestExampleImportsRootInternal(t *testing.T) {
	out := runFixture(t)
	want := wantLine(filepath.Join("zeta", "main.go"),
		"github.com/victorzhuk/gohan/internal/compat",
		"root internal package")
	if !strings.Contains(out, want) {
		t.Fatalf("root internal import not flagged, want line:\n%s\ngot:\n%s", want, out)
	}
}

func TestNewExampleEntersInventory(t *testing.T) {
	out := runFixture(t)
	if !slices.Contains(inventoryNames(t, out), "delta") {
		t.Fatalf("directory-only example delta not discovered:\n%s", out)
	}
	want := wantLine(filepath.Join("delta", "main.go"),
		"github.com/victorzhuk/gohan/examples/gamma",
		"sibling example package")
	if !strings.Contains(out, want) {
		t.Fatalf("directory-only example not rejected, want line:\n%s\ngot:\n%s", want, out)
	}
}

func TestRealExamplesTreeClean(t *testing.T) {
	var out bytes.Buffer
	if err := checkImports("../../examples", &out); err != nil {
		t.Fatalf("real examples tree is not clean: %v\n%s", err, out.String())
	}
	shipped := []string{
		"camunda-invoice",
		"catalog-enrichment",
		"data-analyst",
		"excursions",
		"invoice-extraction",
		"kafka-refunds",
		"ops-agent",
		"pr-review",
		"quickstart",
		"research-report",
		"support-triage",
		"temporal-travel",
	}
	if names := inventoryNames(t, out.String()); !slices.Equal(names, shipped) {
		t.Fatalf("inventory mismatch:\n got %v\nwant %v", names, shipped)
	}
}

func TestTestinfraCheckedForForbiddenImports(t *testing.T) {
	root := t.TempDir()
	exDir := filepath.Join(root, "alpha")
	tiDir := filepath.Join(root, "testinfra")
	if err := os.MkdirAll(exDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(tiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(exDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tiDir, "helper.go"), []byte("package testinfra\nimport _ \"github.com/victorzhuk/gohan/internal/compat\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := checkImports(root, &out); err == nil {
		t.Fatalf("testinfra root internal import passed:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "root internal package") {
		t.Fatalf("expected root internal package violation:\n%s", out.String())
	}
	if err := os.WriteFile(filepath.Join(tiDir, "helper.go"), []byte("package testinfra\nimport _ \"github.com/victorzhuk/gohan/examples/alpha\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := checkImports(root, &out); err == nil || !strings.Contains(out.String(), "sibling example package") {
		t.Fatalf("testinfra sibling import passed or wrong reason:\n%s", out.String())
	}
	if err := os.WriteFile(filepath.Join(tiDir, "helper.go"), []byte("package testinfra\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := checkImports(root, &out); err != nil {
		t.Fatalf("clean testinfra failed: %v\n%s", err, out.String())
	}
	if names := inventoryNames(t, out.String()); !slices.Equal(names, []string{"alpha"}) {
		t.Fatalf("inventory = %v, want [alpha]", names)
	}
}
