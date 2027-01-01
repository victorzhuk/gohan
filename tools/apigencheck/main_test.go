package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareTreesReportsEveryMismatch(t *testing.T) {
	committed := t.TempDir()
	generated := t.TempDir()

	writeFile(t, filepath.Join(committed, "keep.go"), "package gen\n")
	writeFile(t, filepath.Join(committed, "gone.go"), "package gen\n")
	writeFile(t, filepath.Join(committed, "routes_router.go"), "case \"/old\":\n")
	writeFile(t, filepath.Join(generated, "keep.go"), "package gen\n")
	writeFile(t, filepath.Join(generated, "new.go"), "package gen\n")
	writeFile(t, filepath.Join(generated, "routes_router.go"), "case \"/v1/new\":\n")

	err := compareTrees(committed, generated)
	if err == nil {
		t.Fatal("compareTrees reported no mismatch")
	}
	report := err.Error()
	for _, want := range []string{
		"apigencheck: missing generated file: gone.go",
		"apigencheck: unexpected generated file: new.go",
		"apigencheck: divergent generated file: routes_router.go",
		"apigencheck: divergent route: /old",
		"apigencheck: divergent route: /v1/new",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report misses %q\ngot:\n%s", want, report)
		}
	}
	if route := strings.Index(report, "divergent route: /old"); route > strings.Index(report, "divergent generated file") {
		t.Errorf("route lines must precede the file lines:\n%s", report)
	}
}

func TestCompareTreesFailsOnEmptyTree(t *testing.T) {
	filled := t.TempDir()
	writeFile(t, filepath.Join(filled, "keep.go"), "package gen\n")
	empty := t.TempDir()

	if err := compareTrees(empty, filled); err == nil || !strings.Contains(err.Error(), "apigencheck: empty tree") {
		t.Fatalf("empty committed tree: err = %v, want an empty-tree failure", err)
	}
	if err := compareTrees(filled, empty); err == nil || !strings.Contains(err.Error(), "apigencheck: empty tree") {
		t.Fatalf("empty generated tree: err = %v, want an empty-tree failure", err)
	}
}

func TestHTTPScenarios(t *testing.T) {
	t.Run("interop.http-openapi-matches-handlers", func(t *testing.T) {
		bin := filepath.Join(t.TempDir(), "apigencheck")
		build := exec.Command("go", "build", "-o", bin, ".")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build apigencheck: %v\n%s", err, out)
		}

		run := func(args ...string) (int, string) {
			var out bytes.Buffer
			cmd := exec.CommandContext(t.Context(), bin, args...)
			cmd.Dir = filepath.Join("..", "..")
			cmd.Stdout = &out
			cmd.Stderr = &out
			err := cmd.Run()
			if err == nil {
				return 0, out.String()
			}
			if exit, ok := errors.AsType[*exec.ExitError](err); ok {
				return exit.ExitCode(), out.String()
			}
			t.Fatalf("run apigencheck: %v", err)
			return 0, ""
		}

		code, out := run()
		if code != 0 || strings.TrimSpace(out) != "" {
			t.Fatalf("pristine spec check: exit %d, output %q, want exit 0 and empty output", code, out)
		}

		src, err := os.ReadFile(filepath.Join("..", "..", "api", "gohan.yaml"))
		if err != nil {
			t.Fatalf("read spec: %v", err)
		}
		marker := "paths:\n"
		probe := "  /probe:\n    get:\n      operationId: probeRoute\n      responses:\n        \"204\": {description: ok}\n"
		spec := strings.Replace(string(src), marker, marker+probe, 1)
		if spec == string(src) {
			t.Fatal("spec has no paths: marker to splice the probe route into")
		}
		specPath := filepath.Join(t.TempDir(), "gohan.yaml")
		if err := os.WriteFile(specPath, []byte(spec), 0o600); err != nil {
			t.Fatalf("write patched spec: %v", err)
		}

		code, out = run("-spec", specPath)
		if code == 0 {
			t.Fatalf("patched spec check exited 0, want divergence: %q", out)
		}
		if !strings.Contains(out, "divergent route: /probe") {
			t.Fatalf("patched spec check output %q, want divergent route: /probe", out)
		}
	})
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}
