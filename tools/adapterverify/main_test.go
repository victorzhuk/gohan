package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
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

func TestRunListsPendingWithoutFailing(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/httpapi")
	writeFixtureModule(t, repo, "httpapi", "v0.3.0")
	writeFakeGo(t, "{}\n", "")

	var out, errBuf bytes.Buffer
	if err := runIn(repo, nil, &out, &errBuf); err != nil {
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

	var out, errBuf bytes.Buffer
	if err := runIn(repo, []string{"-list"}, &out, &errBuf); err != nil {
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
	writeGoWork(t, repo, ".", "./adapter/anthropic")
	writeFixtureModule(t, repo, "anthropic", "v0.2.0")
	writeFakeGo(t,
		`{"Path":"github.com/victorzhuk/gohan","Version":"v0.2.0"}`+"\n",
		`{"Action":"pass","Package":"x","Test":"TestUnrelated"}`+"\n",
	)

	var out, errBuf bytes.Buffer
	err := runIn(repo, []string{"-mod", "adapter/anthropic"}, &out, &errBuf)
	if err == nil {
		t.Fatalf("runIn succeeded, want failure for missing witness event; output = %q", out.String())
	}
	if !strings.Contains(out.String(), "TestModelConformance") || !strings.Contains(out.String(), "no passing test event") {
		t.Fatalf("output = %q, want FAIL naming the missing witness", out.String())
	}
}

func TestRunFailsOnUnknownModule(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/ghostmod")
	writeFixtureModule(t, repo, "ghostmod", "v0.2.0")
	writeFakeGo(t, "{}\n", "")

	var out, errBuf bytes.Buffer
	if err := runIn(repo, nil, &out, &errBuf); err == nil {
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

	var out, errBuf bytes.Buffer
	if err := runIn(repo, []string{"-list", "-mod", "adapter/nope"}, &out, &errBuf); err == nil {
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
	if _, err := resolveSubjects(repo, moduleStatuses); err == nil {
		t.Fatalf("resolveSubjects succeeded, want disagreement refusal")
	} else if !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("error = %v, want disagreement refusal", err)
	}
}

func TestCheckWitnessesRefusesEligibleWithoutWitnesses(t *testing.T) {
	statuses := map[string]moduleStatus{"solo": {}}
	if err := checkWitnesses([]string{"solo"}, statuses); err == nil {
		t.Fatalf("checkWitnesses succeeded, want refusal for witness-less eligible module")
	}
	if err := checkWitnesses([]string{"httpapi"}, moduleStatuses); err != nil {
		t.Fatalf("checkWitnesses(httpapi): %v", err)
	}
	if err := checkWitnesses([]string{"anthropic"}, moduleStatuses); err != nil {
		t.Fatalf("checkWitnesses(anthropic): %v", err)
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

// TestPendingReasonVersionMatchesExpectedPin keeps a pending module's pin
// and its pending reason on the same version: the pin is the version that
// unblocks the module, so the two must not name different releases.
func TestPendingReasonVersionMatchesExpectedPin(t *testing.T) {
	for base, st := range moduleStatuses {
		if st.kind != statusPending {
			continue
		}
		rest, ok := strings.CutPrefix(st.reason, "root ")
		if !ok || rest == "" {
			t.Errorf("adapter/%s pending reason %q does not name a root version", base, st.reason)
			continue
		}
		tag, _, _ := strings.Cut(rest, " ")
		if got := expectedRoot("adapter/" + base); got != tag {
			t.Errorf("adapter/%s pins %s but its pending reason names %s; the pin must be the version that unblocks the module", base, got, tag)
		}
	}
}

func TestExpectedRootsMirrorGoModPins(t *testing.T) {
	cases := map[string]string{
		"adkgo": "v0.2.0", "agui": "v0.3.0", "anthropic": "v0.2.0",
		"cel": "v0.2.0", "docker": "v0.2.0", "e2b": "v0.2.0", "eino": "v0.2.0",
		"httpapi": "v0.4.0", "jev": "v0.2.0", "langfuse": "v0.3.0",
		"lispico": "v0.2.0", "mcp": "v0.3.0", "openai": "v0.2.0",
		"openfeature": "v0.3.0", "otel": "v0.3.0", "postgres": "v0.2.0",
		"redis": "v0.3.0",
	}
	for base, want := range cases {
		if got := expectedRoot("adapter/" + base); got != want {
			t.Errorf("expectedRoot(adapter/%s) = %s, want %s", base, got, want)
		}
	}
}

func TestRunSweepPassesEligibleModule(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/anthropic")
	writeFixtureModule(t, repo, "anthropic", "v0.2.0")
	writeFakeGo(t,
		`{"Path":"github.com/victorzhuk/gohan","Version":"v0.2.0"}`+"\n",
		`{"Action":"pass","Package":"x","Test":"TestModelConformance"}`+"\n",
	)

	var out, errBuf bytes.Buffer
	if err := runIn(repo, nil, &out, &errBuf); err != nil {
		t.Fatalf("runIn: %v; output = %q", err, out.String())
	}
	if !strings.Contains(out.String(), "adapter/anthropic PASS (") {
		t.Fatalf("output = %q, want the eligible module to pass", out.String())
	}
}

func TestRunExplicitPendingModuleFails(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/httpapi")
	writeFixtureModule(t, repo, "httpapi", "v0.3.0")
	writeFakeGo(t, "{}\n", "")

	var out, errBuf bytes.Buffer
	err := runIn(repo, []string{"-mod", "adapter/httpapi"}, &out, &errBuf)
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

	var out, errBuf bytes.Buffer
	err := runIn(repo, []string{"-mod", "adapter/e2b"}, &out, &errBuf)
	if err == nil {
		t.Fatalf("runIn succeeded, want nonzero for an explicitly requested blocked module; output = %q", out.String())
	}
	if !strings.Contains(out.String(), "adapter/e2b UNVERIFIED (blocked:") {
		t.Fatalf("output = %q, want UNVERIFIED line for the blocked module", out.String())
	}
}

func TestRunMixedExplicitRequestVerifiesEligibleAndFails(t *testing.T) {
	repo := newRepo(t)
	writeGoWork(t, repo, ".", "./adapter/anthropic", "./adapter/httpapi")
	writeFixtureModule(t, repo, "anthropic", "v0.2.0")
	writeFixtureModule(t, repo, "httpapi", "v0.3.0")
	writeFakeGo(t,
		`{"Path":"github.com/victorzhuk/gohan","Version":"v0.2.0"}`+"\n",
		`{"Action":"pass","Package":"x","Test":"TestModelConformance"}`+"\n",
	)

	var out, errBuf bytes.Buffer
	err := runIn(repo, []string{"-mod", "adapter/anthropic", "-mod", "adapter/httpapi"}, &out, &errBuf)
	if err == nil {
		t.Fatalf("runIn succeeded, want nonzero for the pending part of a mixed request; output = %q", out.String())
	}
	if !strings.Contains(out.String(), "adapter/anthropic PASS (") {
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
		err := runIn(repo, nil, &out, &errBuf)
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
