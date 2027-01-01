package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// recipeBlock extracts the justfile block of one recipe: from its header line
// at column zero, including parameters, through its indented body.
func recipeBlock(justfile, name string) (string, bool) {
	lines := strings.Split(justfile, "\n")
	start := -1
	for i, line := range lines {
		if !strings.HasPrefix(line, name) || len(line) == len(name) {
			continue
		}
		next := line[len(name)]
		if (next == ' ' || next == '\t' || next == ':') && strings.Contains(line, ":") {
			start = i
			break
		}
	}
	if start < 0 {
		return "", false
	}
	for end := start + 1; end < len(lines); end++ {
		line := lines[end]
		if line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			return strings.Join(lines[start:end], "\n"), true
		}
	}
	return strings.Join(lines[start:], "\n"), true
}

func TestReleaseRecipeContract(t *testing.T) {
	justRaw, err := os.ReadFile(filepath.Join("..", "..", "justfile"))
	if err != nil {
		t.Fatalf("read justfile: %v", err)
	}
	justfile := string(justRaw)

	block, ok := recipeBlock(justfile, "adapters-verify")
	if !ok {
		t.Fatal("justfile has no adapters-verify recipe")
	}
	if !strings.Contains(block, "tools/adapterverify") && !strings.Contains(block, "GOWORK=off") {
		t.Error("adapters-verify neither calls the Go verifier (tools/adapterverify) nor sets GOWORK=off")
	}
	for _, banned := range []string{"git tag", "goreleaser", "git push"} {
		if strings.Contains(block, banned) {
			t.Errorf("adapters-verify must be verification-only but contains %q", banned)
		}
	}

	ciRaw, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatalf("read ci.yml: %v", err)
	}
	ci := string(ciRaw)
	if !strings.Contains(ci, "just adapters-verify") {
		t.Error("ci.yml does not invoke the exact recipe name adapters-verify")
	}
	for _, banned := range []string{"git tag", "goreleaser", "git push"} {
		if strings.Contains(ci, banned) {
			t.Errorf("ci.yml must stay verification-only but contains %q", banned)
		}
	}
}

func gitTags(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("git", "tag", "--list").CombinedOutput()
	if err != nil {
		t.Fatalf("git tag --list: %v", err)
	}
	return string(out)
}

const fixtureModulePath = "fixture.example/verify"

// gohanProxyFile writes a file:// GOPROXY root serving synthetic
// github.com/victorzhuk/gohan modules for the given versions. The stub
// artifact is a serveable stdlib-only package; it proves runner behavior,
// not real adapter conformance. Retired pins stay served on purpose: the
// refusal fixtures require them as deliberately wrong versions.
func gohanProxyFile(t *testing.T, versions ...string) string {
	t.Helper()
	proxy := t.TempDir()
	esc := filepath.Join(proxy, "github.com", "victorzhuk", "gohan", "@v")
	if err := os.MkdirAll(esc, 0o755); err != nil {
		t.Fatalf("create proxy dir: %v", err)
	}
	gomod := "module github.com/victorzhuk/gohan\n\ngo 1.27.1\n"
	stub := fmt.Sprintf("package gohan\n\n// Version is the stub release identity for the verification fixture.\nconst Version = %q\n", versions[len(versions)-1])
	for _, v := range versions {
		prefix := "github.com/victorzhuk/gohan@" + v
		write := func(name, content string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(esc, name), []byte(content), 0o644); err != nil {
				t.Fatalf("write proxy %s: %v", name, err)
			}
		}
		write(v+".mod", gomod)
		write(v+".info", fmt.Sprintf(`{"Version":%q,"Time":"2026-01-01T00:00:00Z"}`, v))
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, entry := range []struct{ name, body string }{
			{prefix + "/go.mod", gomod},
			{prefix + "/gohan.go", stub},
		} {
			w, err := zw.Create(entry.name)
			if err != nil {
				t.Fatalf("zip %s: %v", entry.name, err)
			}
			if _, err := w.Write([]byte(entry.body)); err != nil {
				t.Fatalf("zip %s: %v", entry.name, err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatalf("close zip: %v", err)
		}
		if err := os.WriteFile(filepath.Join(esc, v+".zip"), buf.Bytes(), 0o644); err != nil {
			t.Fatalf("write proxy zip: %v", err)
		}
		list := strings.Join(versions, "\n") + "\n"
		write("list", list)
	}
	return "file://" + proxy
}

// fixtureSpec describes one disposable module copy for the CLI harness.
type fixtureSpec struct {
	dirName      string
	withReplace  bool
	rootVersion  string
	passingTests []string
	skippedTests []string
}

// writeFixtureModule creates a minimal stdlib-only module. A dirName of
// jev makes the verifier require TestJevDecider; stub tests with
// those names provide the synthetic positive control. When a root
// requirement is present it pre-seeds go.sum through the fixture proxy so
// the verifier's download cannot be accused of changing manifests.
func writeFixtureModule(t *testing.T, spec fixtureSpec, proxy string) string {
	t.Helper()
	dir := t.TempDir()
	dir = filepath.Join(dir, spec.dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create fixture dir: %v", err)
	}
	gomod := "module " + fixtureModulePath + "\n\ngo 1.27.1\n"
	if spec.rootVersion != "" {
		gomod += "\nrequire github.com/victorzhuk/gohan " + spec.rootVersion + "\n"
	}
	if spec.withReplace {
		gomod += "\nreplace github.com/victorzhuk/gohan => ../../\n"
	}
	files := map[string]string{
		"go.mod":  gomod,
		"main.go": "package main\n\nimport _ \"github.com/victorzhuk/gohan\"\n\nfunc main() {}\n",
	}
	var test strings.Builder
	test.WriteString("package main\n\nimport \"testing\"\n\n")
	for _, name := range spec.passingTests {
		fmt.Fprintf(&test, "func %s(t *testing.T) {}\n\n", name)
	}
	for _, name := range spec.skippedTests {
		fmt.Fprintf(&test, "func %s(t *testing.T) { t.Skip(\"fixture skip\") }\n\n", name)
	}
	if len(spec.passingTests)+len(spec.skippedTests) > 0 {
		files["verify_test.go"] = test.String()
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write fixture %s: %v", name, err)
		}
	}
	if spec.rootVersion != "" && !spec.withReplace {
		cmd := exec.Command("go", "mod", "download", "github.com/victorzhuk/gohan")
		cmd.Dir = dir
		cmd.Env = fixtureEnv(t, proxy, "")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("seed fixture go.sum: %v\n%s", err, out)
		}
	}
	return dir
}

// fixtureEnv builds the environment the verifier and its children run with:
// GOWORK=off, the fixture file:// proxy, sumdb bypassed only for the
// synthetic fixture module, and an isolated module cache.
func fixtureEnv(t *testing.T, proxy, modCache string) []string {
	t.Helper()
	if modCache == "" {
		modCache = t.TempDir()
		t.Cleanup(func() {
			_ = filepath.WalkDir(modCache, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					return os.Chmod(path, 0o755)
				}
				return os.Chmod(path, 0o644)
			})
		})
	}
	return append(os.Environ(),
		"GOWORK=off",
		"GOPROXY="+proxy,
		"GONOSUMDB=github.com/victorzhuk/gohan",
		"GOMODCACHE="+modCache,
	)
}

// writeReleaseTree assembles the disposable release inventory the verifier
// requires: a root whose go.work use block and adapter/ directory agree on
// exactly one fixture module, because the verifier only accepts
// adapter/<base> subjects from the inventory it names.
func writeReleaseTree(t *testing.T, modDir string) string {
	t.Helper()
	repo := t.TempDir()
	base := filepath.Base(modDir)
	adapterDir := filepath.Join(repo, "adapter", base)
	if err := os.MkdirAll(filepath.Dir(adapterDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(adapterDir, os.DirFS(modDir)); err != nil {
		t.Fatal(err)
	}
	goWork := "go 1.27\n\nuse ./adapter/" + base + "\n"
	if err := os.WriteFile(filepath.Join(repo, "go.work"), []byte(goWork), 0o644); err != nil {
		t.Fatal(err)
	}
	return repo
}

func runVerifier(t *testing.T, bin, modDir, proxy string) (string, int) {
	t.Helper()
	repo := writeReleaseTree(t, modDir)
	var stdout bytes.Buffer
	cmd := exec.Command(bin, "-mod", "adapter/"+filepath.Base(modDir))
	cmd.Dir = repo
	cmd.Env = fixtureEnv(t, proxy, "")
	cmd.Stdout = &stdout
	cmd.Stderr = &stdout
	err := cmd.Run()
	code := 0
	if err != nil {
		exitErr, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatalf("run adapterverify: %v\n%s", err, stdout.String())
		}
		code = exitErr.ExitCode()
	}
	return stdout.String(), code
}

func TestReleaseVerificationCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go and git subprocesses")
	}

	// v0.4.1 is the only release-eligible root pin. The retired v0.2.0
	// (jev) and v0.3.0 (otel) pins stay served as deliberately wrong pins.
	proxy := gohanProxyFile(t, "v0.2.0", "v0.3.0", "v0.4.1")
	before := gitTags(t)

	bin := filepath.Join(t.TempDir(), "adapterverify")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Dir = filepath.Join("..", "adapterverify")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build adapterverify: %v\n%s", err, out)
	}

	// replacement-refused: a valid v0.4.1 pin plus a replace directive, so
	// the replace directive alone is refused and named.
	refused := writeFixtureModule(t, fixtureSpec{dirName: "jev", withReplace: true, rootVersion: "v0.4.1"}, proxy)
	out, code := runVerifier(t, bin, refused, proxy)
	if code == 0 {
		t.Fatalf("verifier accepted a go.mod with a replace directive; exit 0, output:\n%s", out)
	}
	if !strings.Contains(out, fixtureModulePath) {
		t.Errorf("refusal output does not name the module %s; output:\n%s", fixtureModulePath, out)
	}
	if !strings.Contains(out, "replace directive") {
		t.Errorf("refusal output does not name the replace directive; output:\n%s", out)
	}

	// wrong-root-refused: jev's retired v0.2.0 pin is now a deliberately
	// wrong pin; a root requirement other than v0.4.1 is refused before any
	// command rewrites or fetches it.
	wrongRoot := writeFixtureModule(t, fixtureSpec{dirName: "jev", rootVersion: "v0.2.0"}, proxy)
	out, code = runVerifier(t, bin, wrongRoot, proxy)
	if code == 0 {
		t.Fatalf("verifier accepted a go.mod requiring gohan v0.2.0; exit 0, output:\n%s", out)
	}
	if !strings.Contains(out, "v0.4.1") {
		t.Errorf("wrong-root refusal does not name the required version v0.4.1; output:\n%s", out)
	}
	if !strings.Contains(out, "v0.2.0") {
		t.Errorf("wrong-root refusal does not name the refused pin v0.2.0; output:\n%s", out)
	}

	// otel-expected-root-refused: adapter/otel must pin the v0.4.1 root
	// carrying its telemetry export contracts. Its retired v0.3.0 pin stays
	// served as a deliberately wrong pin, and the refusal names the required
	// version before any command rewrites or fetches the manifest.
	otelWrong := writeFixtureModule(t, fixtureSpec{dirName: "otel", rootVersion: "v0.3.0"}, proxy)
	out, code = runVerifier(t, bin, otelWrong, proxy)
	if code == 0 {
		t.Fatalf("verifier accepted adapter/otel pinning root v0.3.0; exit 0, output:\n%s", out)
	}
	if !strings.Contains(out, "v0.4.1") {
		t.Errorf("otel expected-root refusal does not name the required version v0.4.1; output:\n%s", out)
	}
	if !strings.Contains(out, "v0.3.0") {
		t.Errorf("otel expected-root refusal does not name the refused pin v0.3.0; output:\n%s", out)
	}

	// clean-module positive control: direct v0.4.1 root requirement and an
	// observed passing TestJevDecider stub are accepted.
	clean := writeFixtureModule(t, fixtureSpec{
		dirName:      "jev",
		rootVersion:  "v0.4.1",
		passingTests: []string{"TestJevDecider"},
	}, proxy)
	out, code = runVerifier(t, bin, clean, proxy)
	if code != 0 {
		t.Fatalf("verifier refused a clean module copy (positive control failed); exit %d, output:\n%s", code, out)
	}
	if !strings.Contains(out, "PASS") {
		t.Errorf("clean-module run does not report PASS; output:\n%s", out)
	}

	// missing-required-conformance-refused: an unrelated passing test
	// cannot satisfy the required entry point.
	missing := writeFixtureModule(t, fixtureSpec{
		dirName:      "jev",
		rootVersion:  "v0.4.1",
		passingTests: []string{"TestUnrelatedHappiness"},
	}, proxy)
	out, code = runVerifier(t, bin, missing, proxy)
	if code == 0 {
		t.Fatalf("verifier accepted a module whose required TestJevDecider never ran; exit 0, output:\n%s", out)
	}
	if !strings.Contains(out, "TestJevDecider") {
		t.Errorf("missing-conformance refusal does not name TestJevDecider; output:\n%s", out)
	}

	// skipped-conformance-refused: a SKIP is not a pass.
	skipped := writeFixtureModule(t, fixtureSpec{
		dirName:      "jev",
		rootVersion:  "v0.4.1",
		passingTests: []string{"TestOtherHappiness"},
		skippedTests: []string{"TestJevDecider"},
	}, proxy)
	out, code = runVerifier(t, bin, skipped, proxy)
	if code == 0 {
		t.Fatalf("verifier accepted a module whose required TestJevDecider was skipped; exit 0, output:\n%s", out)
	}
	if !strings.Contains(out, "skipped") {
		t.Errorf("skipped-conformance refusal does not state the skip; output:\n%s", out)
	}
	if !strings.Contains(out, "TestJevDecider") {
		t.Errorf("skipped-conformance refusal does not name TestJevDecider; output:\n%s", out)
	}

	if after := gitTags(t); after != before {
		t.Fatalf("git tag --list changed during verification:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
