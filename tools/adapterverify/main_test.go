package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const rootRequire = "github.com/victorzhuk/gohan"

// writeFakeGo installs a shell script named go on PATH that records every
// invocation into invocations.log and replays canned output for the list and
// test subcommands the verifier runs. PATH holds only the fake binary, so
// verification never reaches a real toolchain.
func writeFakeGo(t *testing.T, listJSON, testEvents string) {
	t.Helper()
	base := t.TempDir()
	bin := filepath.Join(base, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	listPath := filepath.Join(base, "list.json")
	eventsPath := filepath.Join(base, "events.json")
	for path, data := range map[string]string{
		listPath:   listJSON,
		eventsPath: testEvents,
	} {
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$*\" >> " + filepath.Join(base, "invocations.log") + "\n" +
		"for a in \"$@\"; do\n" +
		"  [ \"$a\" = list ] && { /bin/cat " + listPath + "; exit 0; }\n" +
		"  [ \"$a\" = test ] && { /bin/cat " + eventsPath + "; exit 0; }\n" +
		"done\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

// writeFixtureModule creates adapter/<base> with a go.mod requiring the root
// at the given version.
func writeFixtureModule(t *testing.T, repo, base, require string) {
	t.Helper()
	dir := filepath.Join(repo, "adapter", base)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	goMod := "module " + rootRequire + "/adapter/" + base + "\n\ngo 1.27\n\nrequire " + rootRequire + " " + require + "\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeGoWork writes a minimal go.work use block for the given entries.
func writeGoWork(t *testing.T, repo string, uses ...string) {
	t.Helper()
	var b strings.Builder
	b.WriteString("go 1.27\n\nuse (\n")
	for _, u := range uses {
		b.WriteString("\t" + u + "\n")
	}
	b.WriteString(")\n")
	if err := os.WriteFile(filepath.Join(repo, "go.work"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

func newRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	return repo
}

// pendingRoot returns a pending status whose reason names root as the
// version that will unblock the module.
func pendingRoot(root string) moduleStatus {
	return moduleStatus{kind: statusPending, reason: "root " + root}
}

// rootPin returns the root version the inventory requires for a fixture
// module base, so fixture go.mod files and canned go list output stay
// pinned to whatever expectedRoots declares.
func rootPin(base string) string {
	return expectedRoot(filepath.Join("adapter", base))
}

// rootListJSON renders the canned go list -m -json object selecting the
// root module at pin.
func rootListJSON(pin string) string {
	return fmt.Sprintf(`{"Path":%q,"Version":%q}`+"\n", rootRequire, pin)
}

// versionToken returns the first vX.Y.Z token in a status reason, so a
// pending reason may carry legitimate explanatory suffixes around the
// version it names.
func versionToken(reason string) string {
	return regexp.MustCompile(`v[0-9]+\.[0-9]+\.[0-9]+`).FindString(reason)
}

func TestRunListsPendingWithoutFailing(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/httpapi")
	writeFixtureModule(t, repo, "httpapi", "v0.3.0")
	writeFakeGo(t, "{}\n", "")
	statuses := map[string]moduleStatus{"httpapi": pendingRoot("v0.4.0")}

	var out, errBuf bytes.Buffer
	if err := runIn(repo, nil, statuses, &out, &errBuf); err != nil {
		t.Fatalf("runIn: %v", err)
	}
	if !strings.Contains(out.String(), "adapter/httpapi") || !strings.Contains(out.String(), "SKIP (pending:root v0.4.0)") {
		t.Fatalf("output = %q, want pending module listed as SKIP", out.String())
	}
	if !strings.Contains(out.String(), "release verification incomplete: 1 unverified module(s): adapter/httpapi") {
		t.Fatalf("output = %q, want the incomplete-sweep summary", out.String())
	}
}

func TestRunListFlagPrintsInventoryAndSucceeds(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/httpapi")
	writeFixtureModule(t, repo, "httpapi", "v0.3.0")
	writeFakeGo(t, "{}\n", "")
	statuses := map[string]moduleStatus{"httpapi": pendingRoot("v0.4.0")}

	var out, errBuf bytes.Buffer
	if err := runIn(repo, []string{"-list"}, statuses, &out, &errBuf); err != nil {
		t.Fatalf("runIn -list: %v", err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("lines = %d (%q), want exactly one inventory line", len(lines), out.String())
	}
	for _, want := range []string{"adapter/httpapi", "pending:root v0.4.0", "TestHTTPScenarios,TestHealth"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("line %q misses %q", lines[0], want)
		}
	}
}

func TestRunFailsWhenWitnessEventMissing(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/jev")
	pin := rootPin("jev")
	writeFixtureModule(t, repo, "jev", pin)
	writeFakeGo(t, rootListJSON(pin),
		`{"Action":"pass","Package":"x","Test":"TestUnrelated"}`+"\n",
	)
	statuses := map[string]moduleStatus{"jev": {}}

	var out, errBuf bytes.Buffer
	err := runIn(repo, []string{"-mod", "adapter/jev"}, statuses, &out, &errBuf)
	if err == nil {
		t.Fatalf("runIn succeeded, want failure for missing witness event; output = %q", out.String())
	}
	if !strings.Contains(out.String(), "TestJevDecider") || !strings.Contains(out.String(), "no passing test event") {
		t.Fatalf("output = %q, want FAIL naming the missing witness", out.String())
	}
}

func TestRunFailsOnUnknownModule(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/ghostmod")
	writeFixtureModule(t, repo, "ghostmod", "v0.2.0")
	writeFakeGo(t, "{}\n", "")

	var out, errBuf bytes.Buffer
	if err := runIn(repo, nil, map[string]moduleStatus{}, &out, &errBuf); err == nil {
		t.Fatalf("runIn succeeded, want failure for module outside the inventory")
	} else if !strings.Contains(err.Error(), "adapter/ghostmod is not in the release inventory") {
		t.Fatalf("error = %v, want unknown-module refusal", err)
	}
}

func TestRunFailsOnUnknownModFlag(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/httpapi")
	writeFixtureModule(t, repo, "httpapi", "v0.3.0")
	writeFakeGo(t, "{}\n", "")
	statuses := map[string]moduleStatus{"httpapi": pendingRoot("v0.4.0")}

	var out, errBuf bytes.Buffer
	if err := runIn(repo, []string{"-list", "-mod", "adapter/nope"}, statuses, &out, &errBuf); err == nil {
		t.Fatalf("runIn succeeded, want failure for unknown -mod value")
	} else if !strings.Contains(err.Error(), "unknown adapter module adapter/nope") {
		t.Fatalf("error = %v, want unknown adapter module", err)
	}
}

func TestResolveSubjectsRefusesGoWorkDiskDisagreement(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/alpha")
	// adapter/alpha exists on disk without a go.mod: not a module, so the
	// go.work set and the disk set disagree.
	if err := os.MkdirAll(filepath.Join(repo, "adapter", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := resolveSubjects(repo, map[string]moduleStatus{}); err == nil {
		t.Fatalf("resolveSubjects succeeded, want disagreement refusal")
	} else if !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("error = %v, want disagreement refusal", err)
	}
}

func TestCheckWitnessesRefusesEligibleWithoutWitnesses(t *testing.T) {
	statuses := map[string]moduleStatus{"solo": {}, "jev": {}}
	if err := checkWitnesses([]string{"solo"}, statuses); err == nil {
		t.Fatalf("checkWitnesses succeeded, want refusal for witness-less eligible module")
	}
	if err := checkWitnesses([]string{"jev"}, statuses); err != nil {
		t.Fatalf("checkWitnesses(jev): %v", err)
	}
}

func TestGoWorkAdapterUsesParsesUseBlock(t *testing.T) {
	repo := newRepo(t)
	goWork := "go 1.27\n\nuse (\n\t.\n\t./examples\n\t./adapter/one\n\t./adapter/two\n\t./adapter/nested/deep\n)\n"
	if err := os.WriteFile(filepath.Join(repo, "go.work"), []byte(goWork), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := goWorkAdapterUses(repo)
	if err != nil {
		t.Fatalf("goWorkAdapterUses: %v", err)
	}
	want := []string{"one", "two"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("uses = %v, want %v", got, want)
	}
}

// TestExpectedRootsMirrorGoModPins keeps the production pin table honest:
// every adapter go.mod must pin exactly the root expectedRoots declares.
func TestExpectedRootsMirrorGoModPins(t *testing.T) {
	dirs, err := filepath.Glob(filepath.Join("..", "..", "adapter", "*"))
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		base := filepath.Base(dir)
		path := filepath.Join(dir, "go.mod")
		if _, err := os.Stat(path); err != nil {
			continue
		}
		want, ok := expectedRoots[base]
		if !ok {
			t.Errorf("adapter/%s has a go.mod but no expectedRoots pin", base)
			continue
		}
		seen[base] = true
		if err := requireRoot(path, "adapter/"+base, rootRequire+"/"+base, want); err != nil {
			t.Error(err)
		}
	}
	for base := range expectedRoots {
		if !seen[base] {
			t.Errorf("expectedRoots names adapter/%s, which has no go.mod", base)
		}
	}
}

func TestRunSweepPassesEligibleModule(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/jev")
	pin := rootPin("jev")
	writeFixtureModule(t, repo, "jev", pin)
	writeFakeGo(t, rootListJSON(pin),
		`{"Action":"pass","Package":"x","Test":"TestJevDecider"}`+"\n",
	)
	statuses := map[string]moduleStatus{"jev": {}}

	var out, errBuf bytes.Buffer
	if err := runIn(repo, nil, statuses, &out, &errBuf); err != nil {
		t.Fatalf("runIn: %v; output = %q", err, out.String())
	}
	if !strings.Contains(out.String(), "adapter/jev PASS (") {
		t.Fatalf("output = %q, want the eligible module to pass", out.String())
	}
}

func TestRunExplicitPendingModuleFails(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/httpapi")
	writeFixtureModule(t, repo, "httpapi", "v0.3.0")
	writeFakeGo(t, "{}\n", "")
	statuses := map[string]moduleStatus{"httpapi": pendingRoot("v0.4.0")}

	var out, errBuf bytes.Buffer
	err := runIn(repo, []string{"-mod", "adapter/httpapi"}, statuses, &out, &errBuf)
	if err == nil {
		t.Fatalf("runIn succeeded, want nonzero for an explicitly requested pending module; output = %q", out.String())
	}
	if !strings.Contains(out.String(), "adapter/httpapi UNVERIFIED (pending:root v0.4.0)") {
		t.Fatalf("output = %q, want UNVERIFIED line for the pending module", out.String())
	}
	if !strings.Contains(err.Error(), "release verification incomplete") {
		t.Fatalf("error = %v, want an incomplete result", err)
	}
}

func TestRunExplicitBlockedModuleFails(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/e2b")
	writeFixtureModule(t, repo, "e2b", "v0.2.0")
	writeFakeGo(t, "{}\n", "")
	statuses := map[string]moduleStatus{
		"e2b": {kind: statusBlocked, reason: "needs a live credential and network transport"},
	}

	var out, errBuf bytes.Buffer
	err := runIn(repo, []string{"-mod", "adapter/e2b"}, statuses, &out, &errBuf)
	if err == nil {
		t.Fatalf("runIn succeeded, want nonzero for an explicitly requested blocked module; output = %q", out.String())
	}
	if !strings.Contains(out.String(), "adapter/e2b UNVERIFIED (blocked:") {
		t.Fatalf("output = %q, want UNVERIFIED line for the blocked module", out.String())
	}
}

func TestRunMixedExplicitRequestVerifiesEligibleAndFails(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/jev", "./adapter/httpapi")
	pin := rootPin("jev")
	writeFixtureModule(t, repo, "jev", pin)
	writeFixtureModule(t, repo, "httpapi", "v0.3.0")
	writeFakeGo(t, rootListJSON(pin),
		`{"Action":"pass","Package":"x","Test":"TestJevDecider"}`+"\n",
	)
	statuses := map[string]moduleStatus{"jev": {}, "httpapi": pendingRoot("v0.4.0")}

	var out, errBuf bytes.Buffer
	err := runIn(repo, []string{"-mod", "adapter/jev", "-mod", "adapter/httpapi"}, statuses, &out, &errBuf)
	if err == nil {
		t.Fatalf("runIn succeeded, want nonzero for the pending part of a mixed request; output = %q", out.String())
	}
	if !strings.Contains(out.String(), "PASS (github.com/victorzhuk/gohan/adapter/jev)") {
		t.Fatalf("output = %q, want the eligible module still verified", out.String())
	}
	if !strings.Contains(out.String(), "UNVERIFIED (pending:root v0.4.0)") {
		t.Fatalf("output = %q, want the pending module unverified", out.String())
	}
}

// TestLocalTagNeverPromotes keeps tags out of the status decision: a local
// v0.4.0 tag must leave httpapi pending exactly like an absent one, because
// publication and isolated conformance, not a tag, unblock a module.
func TestLocalTagNeverPromotes(t *testing.T) {
	statuses := map[string]moduleStatus{"httpapi": pendingRoot("v0.4.0")}
	tagRepo := func(tag bool) string {
		repo := newRepo(t)
		writeGoWork(t, repo, ".", "./adapter/httpapi")
		writeFixtureModule(t, repo, "httpapi", "v0.3.0")
		if !tag {
			return repo
		}
		git := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
			}
		}
		git("init", "-q")
		if err := os.WriteFile(filepath.Join(repo, "snapshot.txt"), []byte("release"), 0o644); err != nil {
			t.Fatal(err)
		}
		git("add", "--", "snapshot.txt")
		git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "chore(fixture): release")
		git("tag", "v0.4.0")
		return repo
	}
	sweep := func(repo string) (string, error) {
		var out, errBuf bytes.Buffer
		err := runIn(repo, nil, statuses, &out, &errBuf)
		return out.String(), err
	}

	absent, absentErr := sweep(tagRepo(false))
	present, presentErr := sweep(tagRepo(true))
	if absentErr != nil || presentErr != nil {
		t.Fatalf("sweep errors: absent %v, present %v", absentErr, presentErr)
	}
	for _, out := range []string{absent, present} {
		if !strings.Contains(out, "SKIP (pending:root v0.4.0)") {
			t.Errorf("output = %q, want httpapi pending in both tag states", out)
		}
	}
	if absent != present {
		t.Fatalf("a local tag changed the sweep output:\nabsent:\n%s\npresent:\n%s", absent, present)
	}
}

// TestProductionInventoryListsCoherently renders the production inventory
// through run and the verifier's own -list path at the workspace root: a
// line per adapter module, an eligible line only with witnesses, a pending
// reason naming its pin version, and e2b still blocked. run owns the
// production inventory; the test judges only the rendered output, never a
// package map, and a passing run already proves the inventory covers every
// adapter module on disk.
func TestProductionInventoryListsCoherently(t *testing.T) {
	t.Chdir(filepath.Join("..", ".."))

	var out, errBuf bytes.Buffer
	if err := run([]string{"-list"}, &out, &errBuf); err != nil {
		t.Fatalf("run -list: %v", err)
	}
	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	seen := map[string]string{}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			t.Fatalf("inventory line %q does not separate module, status and witnesses", line)
		}
		base := strings.TrimPrefix(fields[0], "adapter/")
		status := strings.Join(fields[1:len(fields)-1], " ")
		witnesses := fields[len(fields)-1]
		if _, dup := seen[base]; dup {
			t.Errorf("adapter/%s is listed twice: %q", base, line)
			continue
		}
		seen[base] = status
		switch {
		case status == "eligible":
			if witnesses == "-" {
				t.Errorf("adapter/%s is eligible but carries no conformance witnesses: %q", base, line)
			}
		case strings.HasPrefix(status, "pending:"):
			if got, want := versionToken(status), rootPin(base); got != want {
				t.Errorf("adapter/%s pending reason %q names version %q, want its pin %s", base, status, got, want)
			}
			if witnesses == "" {
				t.Errorf("adapter/%s line carries no witnesses field: %q", base, line)
			}
		case strings.HasPrefix(status, "blocked:"):
			if strings.TrimPrefix(status, "blocked:") == "" {
				t.Errorf("adapter/%s is blocked without a reason: %q", base, line)
			}
		default:
			t.Errorf("adapter/%s has unrecognized inventory status %q", base, status)
		}
	}
	if got := seen["e2b"]; !strings.HasPrefix(got, "blocked:") {
		t.Errorf("e2b status = %q, want a blocked status with its reason", got)
	}
}

func TestAdapterIsolationContract(t *testing.T) {
	t.Run("release.adapter-isolation-required", func(t *testing.T) {
		repo := newRepo(t)
		writeGoWork(t, repo, ".", "./adapter/jev")
		pin := rootPin("jev")
		writeFixtureModule(t, repo, "jev", pin)
		modPath := filepath.Join(repo, "adapter", "jev", "go.mod")
		data, err := os.ReadFile(modPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(modPath, append(data, []byte("\nreplace "+rootRequire+" => ../..\n")...), 0o644); err != nil {
			t.Fatal(err)
		}
		writeFakeGo(t, rootListJSON(pin), `{"Action":"pass","Package":"x","Test":"TestJevDecider"}`+"\n")
		var out, errBuf bytes.Buffer
		err = runIn(repo, []string{"-mod", "adapter/jev"}, map[string]moduleStatus{"jev": {}}, &out, &errBuf)
		if err == nil || !strings.Contains(out.String(), "replace directive") {
			t.Fatalf("replace directive not refused: err=%v out=%q", err, out.String())
		}
	})

	t.Run("indirect comment rejected", func(t *testing.T) {
		_, err := requireLine(rootRequire+" v0.4.6 // indirect", 3, "adapter/x", rootRequire+"/adapter/x", "v0.4.6")
		if err == nil || !strings.Contains(err.Error(), "indirect requirement") {
			t.Fatalf("indirect requirement accepted: %v", err)
		}
	})

	t.Run("per-module timeouts and aggregate deadline", func(t *testing.T) {
		if got := conformanceTimeout("postgres"); got != 30*time.Minute {
			t.Fatalf("postgres timeout = %v, want 30m", got)
		}
		if got := conformanceTimeout("redis"); got != 30*time.Minute {
			t.Fatalf("redis timeout = %v, want 30m", got)
		}
		if got := conformanceTimeout("otel"); got != 10*time.Minute {
			t.Fatalf("otel timeout = %v, want 10m", got)
		}
		dl := defaultAggregateDeadline([]string{"postgres", "redis", "otel"}, map[string]moduleStatus{
			"postgres": {},
			"redis":    {},
			"otel":     {},
		})
		if dl != 76*time.Minute {
			t.Fatalf("defaultAggregateDeadline = %v, want 76m", dl)
		}
	})

	t.Run("postgres requires migrations, retention, and bloat soak for release", func(t *testing.T) {
		req := requiredConformance["postgres"]
		for _, want := range []string{"TestMigrations", "TestRetention", "TestBloatSoak"} {
			if !slices.Contains(req, want) {
				t.Fatalf("requiredConformance[postgres] missing %s: %v", want, req)
			}
		}
		if moduleStatuses["postgres"].kind != statusEligible {
			t.Fatalf("postgres status = %v, want eligible", moduleStatuses["postgres"])
		}
	})
}
