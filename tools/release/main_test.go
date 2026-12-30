package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func stubRunners(t *testing.T, git, gh, just, goR runner) {
	t.Helper()
	savedGit, savedGh, savedJust, savedGo := runGit, runGh, runJust, runGo
	runGit, runGh, runJust, runGo = git, gh, just, goR
	t.Cleanup(func() { runGit, runGh, runJust, runGo = savedGit, savedGh, savedJust, savedGo })
}

func okRunner(stdout string) runner {
	return func([]string) (string, string, error) { return stdout, "", nil }
}

func failRunner(stderr string) runner {
	return func([]string) (string, string, error) { return "", stderr, errors.New("exit status 1") }
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

const testInventory = `adapter/adkgo       eligible   TestConformance
adapter/agui        pending:root v0.3.0 lacks types.EventMeta.ChildRunID  -
adapter/e2b         blocked:needs a live E2B cloud credential (E2B_API_KEY) and network transport  -
adapter/otel        eligible   TestOTelExporter
`

func TestParseTag(t *testing.T) {
	valid := map[string]releaseTag{
		"v0.4.0":                     {kind: "root", version: "v0.4.0"},
		"v10.0.2":                    {kind: "root", version: "v10.0.2"},
		"adapter/otel/v0.1.1":        {kind: "adapter", base: "otel", version: "v0.1.1"},
		"adapter/openfeature/v0.1.0": {kind: "adapter", base: "openfeature", version: "v0.1.0"},
	}
	for tag, want := range valid {
		got, err := parseTag(tag)
		if err != nil {
			t.Fatalf("parseTag(%q): %v", tag, err)
		}
		if got != want {
			t.Fatalf("parseTag(%q) = %+v, want %+v", tag, got, want)
		}
		wantModule := "github.com/victorzhuk/gohan"
		if got.kind == "adapter" {
			wantModule += "/adapter/" + got.base
		}
		if got.module() != wantModule {
			t.Fatalf("parseTag(%q).module() = %q, want %q", tag, got.module(), wantModule)
		}
	}
	for _, tag := range []string{
		"", "v1.2", "v1.2.3-rc.1", "v1.2.3+meta", "V1.2.3", "v01.2.3",
		"v1.2.3.4", "adapter/otel/v1.2", "adapter/otel/", "adapter//v0.1.0",
		"adapter/a/b/v0.1.0", "adapter/otel/v0.1.0 ", "releases/v0.1.0",
	} {
		if _, err := parseTag(tag); err == nil {
			t.Fatalf("parseTag(%q) accepted an invalid tag", tag)
		}
	}
}

func TestParseInventory(t *testing.T) {
	entries, err := parseInventory(testInventory)
	if err != nil {
		t.Fatalf("parseInventory: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("parseInventory returned %d entries: %+v", len(entries), entries)
	}
	if entries[0].base != "adkgo" || entries[0].status != "eligible" || strings.Join(entries[0].witnesses, ",") != "TestConformance" {
		t.Fatalf("adkgo entry wrong: %+v", entries[0])
	}
	if !strings.HasPrefix(entries[1].status, "pending:") || len(entries[1].witnesses) != 0 {
		t.Fatalf("agui entry wrong: %+v", entries[1])
	}
	if !strings.HasPrefix(entries[2].status, "blocked:") {
		t.Fatalf("e2b entry wrong: %+v", entries[2])
	}
	if entries[3].witnesses[0] != "TestOTelExporter" {
		t.Fatalf("otel entry wrong: %+v", entries[3])
	}
	if _, err := parseInventory("garbage line without adapter prefix\n"); err == nil {
		t.Fatal("parseInventory accepted a malformed line")
	}
}

func TestValidateTag(t *testing.T) {
	stubRunners(t, nil, nil, nil, okRunner(testInventory))
	if _, err := validateTag("v0.4.0"); err != nil {
		t.Fatalf("root tag: %v", err)
	}
	if _, err := validateTag("adapter/otel/v0.1.1"); err != nil {
		t.Fatalf("eligible adapter tag: %v", err)
	}
	_, err := validateTag("adapter/agui/v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "pending") {
		t.Fatalf("pending module tag accepted: %v", err)
	}
	_, err = validateTag("adapter/e2b/v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("blocked module tag accepted: %v", err)
	}
	_, err = validateTag("adapter/nope/v0.1.0")
	if err == nil || !strings.Contains(err.Error(), "not in the release inventory") {
		t.Fatalf("unknown module tag accepted: %v", err)
	}
	stubRunners(t, nil, nil, nil, failRunner("boom"))
	if _, err := validateTag("adapter/otel/v0.1.1"); err == nil {
		t.Fatal("inventory failure must fail validation")
	}
}

func TestExtractRootNotes(t *testing.T) {
	changelog := strings.Join([]string{
		"# Changelog",
		"",
		"## [Unreleased]",
		"",
		"## [0.4.0] - 2026-11-28",
		"",
		"Preamble that must stay out of the notes.",
		"",
		"### Root module",
		"",
		"#### Changed",
		"",
		"- Root change one.",
		"- Root change two.",
		"",
		"#### Breaking",
		"",
		"- Break one.",
		"",
		"### Integrations (separate modules)",
		"",
		"- Adapter note that must stay out.",
		"",
		"## [0.3.0] - 2026-11-15",
		"",
		"### Added",
		"",
		"- Old section note.",
		"",
	}, "\n")
	notes, err := extractRootNotes(changelog, "0.4.0")
	if err != nil {
		t.Fatalf("extractRootNotes: %v", err)
	}
	for _, want := range []string{"Root change one.", "Break one."} {
		if !strings.Contains(notes, want) {
			t.Fatalf("notes miss %q: %q", want, notes)
		}
	}
	for _, ban := range []string{"Preamble", "Adapter note", "Old section note", "### Integrations"} {
		if strings.Contains(notes, ban) {
			t.Fatalf("notes contain %q: %q", ban, notes)
		}
	}
	if _, err := extractRootNotes(changelog, "0.9.9"); err == nil {
		t.Fatal("missing release section accepted")
	}
	noRoot := strings.Replace(changelog, "### Root module\n", "### Something else\n", 1)
	if _, err := extractRootNotes(noRoot, "0.4.0"); err == nil {
		t.Fatal("missing Root module subsection accepted")
	}
	empty := strings.Join([]string{
		"## [0.4.0] - 2026-11-28",
		"",
		"### Root module",
		"",
		"### Integrations (separate modules)",
	}, "\n")
	if _, err := extractRootNotes(empty, "0.4.0"); err == nil {
		t.Fatal("empty Root module subsection accepted")
	}
}

func TestAdapterRootPinAndNotes(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "adapter", "otel")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	goMod := strings.Join([]string{
		"module github.com/victorzhuk/gohan/adapter/otel",
		"",
		"go 1.27.1",
		"",
		"require (",
		"\tgithub.com/victorzhuk/gohan v0.4.0",
		"\tpgregory.net/rapid v1.3.0",
		")",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	otel := releaseTag{kind: "adapter", base: "otel", version: "v0.1.1"}
	notes, err := assembleAdapterNotes(root, otel, []string{"TestOTelExporter"})
	if err != nil {
		t.Fatalf("assembleAdapterNotes: %v", err)
	}
	for _, want := range []string{
		"github.com/victorzhuk/gohan/adapter/otel v0.1.1",
		"- Root pin: github.com/victorzhuk/gohan v0.4.0",
		"Conformance scope: TestOTelExporter",
		"go get github.com/victorzhuk/gohan/adapter/otel@v0.1.1",
		"Limitations: None recorded for this release.",
	} {
		if !strings.Contains(notes, want) {
			t.Fatalf("notes miss %q:\n%s", want, notes)
		}
	}
	jev := releaseTag{kind: "adapter", base: "jev", version: "v0.1.0"}
	if err := os.MkdirAll(filepath.Join(root, "adapter", "jev"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "adapter", "jev", "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	jevNotes, err := assembleAdapterNotes(root, jev, []string{"TestJevDecider"})
	if err != nil {
		t.Fatalf("assembleAdapterNotes jev: %v", err)
	}
	if !strings.Contains(jevNotes, "Limitations: The Jev conformance witness runs offline") {
		t.Fatalf("jev limitation missing:\n%s", jevNotes)
	}
	if _, err := assembleAdapterNotes(root, releaseTag{kind: "adapter", base: "ghost", version: "v0.1.0"}, nil); err == nil {
		t.Fatal("missing go.mod accepted")
	}
	bad := strings.Replace(goMod, "github.com/victorzhuk/gohan v0.4.0", "github.com/victorzhuk/gohan dev", 1)
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := assembleAdapterNotes(root, otel, nil); err == nil {
		t.Fatal("non-numeric root pin accepted")
	}
}

func TestWriteNotes(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "adapter", "otel")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	goMod := "module github.com/victorzhuk/gohan/adapter/otel\n\ngo 1.27.1\n\nrequire github.com/victorzhuk/gohan v0.4.0\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, changelogPath), []byte("## [0.4.0] - 2026-11-28\n\n### Root module\n\n- Root note.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubRunners(t, nil, nil, nil, okRunner(testInventory))
	t.Chdir(root)
	var stdout bytes.Buffer
	out := filepath.Join(t.TempDir(), "notes.txt")
	if err := writeNotes("adapter/otel/v0.1.1", out, &stdout); err != nil {
		t.Fatalf("writeNotes adapter: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "go get github.com/victorzhuk/gohan/adapter/otel@v0.1.1") {
		t.Fatalf("adapter notes wrong:\n%s", data)
	}
	if !strings.Contains(stdout.String(), "notes: wrote") {
		t.Fatalf("writeNotes stdout: %q", stdout.String())
	}
	stdout.Reset()
	var rootOut bytes.Buffer
	if err := writeNotes("v0.4.0", "", &rootOut); err != nil {
		t.Fatalf("writeNotes root: %v", err)
	}
	if strings.TrimSpace(rootOut.String()) != "- Root note." {
		t.Fatalf("root notes wrong: %q", rootOut.String())
	}
	if err := writeNotes("adapter/e2b/v0.1.0", "", &stdout); err == nil {
		t.Fatal("notes for a blocked module accepted")
	}
	if err := writeNotes("v0.4.0", "", errWriter{}); err == nil {
		t.Fatal("stdout write error swallowed for stdout notes")
	}
	if err := writeNotes("adapter/otel/v0.1.1", out, errWriter{}); err == nil {
		t.Fatal("stdout write error swallowed for file notes")
	}
}

func runJobsFor(t *testing.T, mutate func(name string, job *ghJob)) []byte {
	t.Helper()
	jobs := make([]ghJob, 0, len(requiredJobs)+1)
	for _, name := range requiredJobs {
		job := ghJob{ID: 900, Name: name, Status: "completed", HeadBranch: ciBranch, HeadSHA: shaFlagTest, HTMLURL: "https://example.test/job/" + name}
		conclusion := "success"
		job.Conclusion = &conclusion
		if mutate != nil {
			mutate(name, &job)
		}
		jobs = append(jobs, job)
	}
	skipped := "skipped"
	jobs = append(jobs, ghJob{ID: 901, Name: "bench", Status: "completed", Conclusion: &skipped, HeadBranch: ciBranch, HeadSHA: shaFlagTest})
	data, err := json.Marshal(jobsResponse{TotalCount: len(jobs), Jobs: jobs})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

const shaFlagTest = "4b946a119843e4d49b8f09f39f006d1d8be04d74"

func TestCIGate(t *testing.T) {
	runOK := func(id int64, branch, sha, event, status, conclusion string) ghRun {
		c := conclusion
		return ghRun{ID: id, Event: event, Status: status, Conclusion: &c, HeadBranch: branch, HeadSHA: sha, Path: ".github/workflows/ci.yml", HTMLURL: "https://example.test/run", RunAttempt: 1}
	}
	inventory := runOK(42, ciBranch, shaFlagTest, "push", "completed", "success")
	marshalRun := func(r ghRun) string {
		data, _ := json.Marshal(r)
		return string(data)
	}

	t.Run("accepts the matching push run with all required jobs", func(t *testing.T) {
		var calls []string
		gh := func(argv []string) (string, string, error) {
			calls = append(calls, argv[1])
			if strings.Contains(argv[1], "/jobs?") {
				return string(runJobsFor(t, nil)), "", nil
			}
			if strings.Contains(argv[1], "actions/runs/42") {
				return marshalRun(inventory), "", nil
			}
			data, _ := json.Marshal(runsResponse{TotalCount: 1, WorkflowRuns: []ghRun{inventory}})
			return string(data), "", nil
		}
		stubRunners(t, nil, gh, nil, nil)
		if err := ciGate("owner/repo", shaFlagTest); err != nil {
			t.Fatalf("ciGate: %v", err)
		}
		if len(calls) != 3 {
			t.Fatalf("expected one runs call, one jobs call and one re-read, got %v", calls)
		}
		if !strings.Contains(calls[0], "actions/workflows/ci.yml/runs?head_sha="+shaFlagTest+"&event=push") {
			t.Fatalf("runs query wrong: %q", calls[0])
		}
		if !strings.Contains(calls[1], "actions/runs/42/attempts/1/jobs") {
			t.Fatalf("jobs query wrong: %q", calls[1])
		}
		if !strings.Contains(calls[2], "actions/runs/42") {
			t.Fatalf("re-read query wrong: %q", calls[2])
		}
	})

	t.Run("rejects a run whose attempt moved while its jobs were read", func(t *testing.T) {
		moved := inventory
		moved.RunAttempt = 2
		moved.Status = "in_progress"
		moved.Conclusion = nil
		gh := func(argv []string) (string, string, error) {
			if strings.Contains(argv[1], "/jobs?") {
				return string(runJobsFor(t, nil)), "", nil
			}
			if strings.Contains(argv[1], "actions/runs/42") {
				return marshalRun(moved), "", nil
			}
			data, _ := json.Marshal(runsResponse{TotalCount: 1, WorkflowRuns: []ghRun{inventory}})
			return string(data), "", nil
		}
		stubRunners(t, nil, gh, nil, nil)
		err := ciGate("owner/repo", shaFlagTest)
		if err == nil || !strings.Contains(err.Error(), "changed from attempt 1 to attempt 2") {
			t.Fatalf("attempt change accepted: %v", err)
		}
	})

	t.Run("fails closed when the re-read fails", func(t *testing.T) {
		gh := func(argv []string) (string, string, error) {
			if strings.Contains(argv[1], "/jobs?") {
				return string(runJobsFor(t, nil)), "", nil
			}
			if strings.Contains(argv[1], "actions/runs/42") {
				return "", "HTTP 502", errors.New("exit status 1")
			}
			data, _ := json.Marshal(runsResponse{TotalCount: 1, WorkflowRuns: []ghRun{inventory}})
			return string(data), "", nil
		}
		stubRunners(t, nil, gh, nil, nil)
		err := ciGate("owner/repo", shaFlagTest)
		if err == nil || !strings.Contains(err.Error(), "failed closed") {
			t.Fatalf("re-read failure not surfaced: %v", err)
		}
	})

	t.Run("fails closed without an attempt number", func(t *testing.T) {
		r := inventory
		r.RunAttempt = 0
		data, _ := json.Marshal(runsResponse{TotalCount: 1, WorkflowRuns: []ghRun{r}})
		gh := func(argv []string) (string, string, error) {
			if strings.Contains(argv[1], "/jobs?") {
				t.Fatal("jobs endpoint must not be called without an attempt number")
			}
			return string(data), "", nil
		}
		stubRunners(t, nil, gh, nil, nil)
		err := ciGate("owner/repo", shaFlagTest)
		if err == nil || !strings.Contains(err.Error(), "attempt") {
			t.Fatalf("missing attempt number accepted: %v", err)
		}
	})

	t.Run("rejects the latest green run for another commit", func(t *testing.T) {
		other := runOK(7, ciBranch, "d71af2bb5308fc227503cb152efd3a246324107e", "push", "completed", "success")
		data, _ := json.Marshal(runsResponse{TotalCount: 1, WorkflowRuns: []ghRun{other}})
		stubRunners(t, nil, okRunner(string(data)), nil, nil)
		err := ciGate("owner/repo", shaFlagTest)
		if err == nil || !strings.Contains(err.Error(), "no completed successful push run") {
			t.Fatalf("accepted a run for another commit: %v", err)
		}
	})

	t.Run("rejects a pull_request run", func(t *testing.T) {
		pr := runOK(8, "feature", shaFlagTest, "pull_request", "completed", "success")
		data, _ := json.Marshal(runsResponse{TotalCount: 1, WorkflowRuns: []ghRun{pr}})
		stubRunners(t, nil, okRunner(string(data)), nil, nil)
		if err := ciGate("owner/repo", shaFlagTest); err == nil {
			t.Fatal("accepted a pull_request run")
		}
	})

	t.Run("rejects an incomplete or failed run", func(t *testing.T) {
		for _, r := range []ghRun{
			runOK(9, ciBranch, shaFlagTest, "push", "in_progress", ""),
			runOK(10, ciBranch, shaFlagTest, "push", "completed", "failure"),
		} {
			data, _ := json.Marshal(runsResponse{TotalCount: 1, WorkflowRuns: []ghRun{r}})
			stubRunners(t, nil, okRunner(string(data)), nil, nil)
			if err := ciGate("owner/repo", shaFlagTest); err == nil {
				t.Fatalf("accepted run %+v", r)
			}
		}
	})

	t.Run("rejects a run with missing or failed required jobs", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(name string, job *ghJob)
			want   string
		}{
			{"missing security", func(name string, job *ghJob) {
				if name == "security" {
					job.Name = "renamed-away"
				}
			}, "missing required jobs"},
			{"failed api-check", func(name string, job *ghJob) {
				if name == "api-check" {
					failure := "failure"
					job.Conclusion = &failure
				}
			}, "not completed successes"},
			{"pending test", func(name string, job *ghJob) {
				if name == "test" {
					job.Status = "in_progress"
				}
			}, "not completed successes"},
			{"job from another commit", func(name string, job *ghJob) {
				job.HeadSHA = "d71af2bb5308fc227503cb152efd3a246324107e"
			}, "reports commit"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				data, _ := json.Marshal(runsResponse{TotalCount: 1, WorkflowRuns: []ghRun{inventory}})
				gh := func(argv []string) (string, string, error) {
					if strings.Contains(argv[1], "/jobs?") {
						return string(runJobsFor(t, tc.mutate)), "", nil
					}
					if strings.Contains(argv[1], "actions/runs/42") {
						return marshalRun(inventory), "", nil
					}
					return string(data), "", nil
				}
				stubRunners(t, nil, gh, nil, nil)
				err := ciGate("owner/repo", shaFlagTest)
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want error %q, got %v", tc.want, err)
				}
			})
		}
	})

	t.Run("paginates the runs list", func(t *testing.T) {
		page := 0
		gh := func(argv []string) (string, string, error) {
			if strings.Contains(argv[1], "/jobs?") {
				return string(runJobsFor(t, nil)), "", nil
			}
			if strings.Contains(argv[1], "actions/runs/42") {
				return marshalRun(inventory), "", nil
			}
			page++
			if page == 1 {
				full := make([]ghRun, 100)
				for i := range full {
					full[i] = runOK(int64(i), ciBranch, "0000000000000000000000000000000000000000", "push", "completed", "success")
				}
				data, _ := json.Marshal(runsResponse{TotalCount: 101, WorkflowRuns: full})
				return string(data), "", nil
			}
			data, _ := json.Marshal(runsResponse{TotalCount: 101, WorkflowRuns: []ghRun{inventory}})
			return string(data), "", nil
		}
		stubRunners(t, nil, gh, nil, nil)
		if err := ciGate("owner/repo", shaFlagTest); err != nil {
			t.Fatalf("ciGate: %v", err)
		}
		if page != 2 {
			t.Fatalf("expected two runs pages, saw %d", page)
		}
	})

	t.Run("fails closed on lookup errors", func(t *testing.T) {
		stubRunners(t, nil, failRunner("HTTP 502"), nil, nil)
		err := ciGate("owner/repo", shaFlagTest)
		if err == nil || !strings.Contains(err.Error(), "failed closed") {
			t.Fatalf("lookup error not surfaced: %v", err)
		}
	})
}

func TestPickBaseline(t *testing.T) {
	head := shaFlagTest
	prev := "d71af2bb5308fc227503cb152efd3a246324107e"
	later := "e81af2bb5308fc227503cb152efd3a246324107e"
	cases := []struct {
		name       string
		candidates []taggedCommit
		ancestors  map[string]bool
		want       taggedCommit
		ok         bool
	}{
		{
			name:       "a tag on HEAD is skipped for the reachable tag before it",
			candidates: []taggedCommit{{tag: "v0.4.2", commit: head}, {tag: "v0.4.1", commit: prev}},
			ancestors:  map[string]bool{head: true, prev: true},
			want:       taggedCommit{tag: "v0.4.1", commit: prev},
			ok:         true,
		},
		{
			name:       "a tag on a later commit is skipped",
			candidates: []taggedCommit{{tag: "v0.4.3", commit: later}},
			ancestors:  map[string]bool{head: true},
			ok:         false,
		},
		{
			name:      "no candidate yields false",
			ancestors: map[string]bool{head: true},
			ok:        false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := pickBaseline(tc.candidates, head, tc.ancestors)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("pickBaseline = %+v, %v; want %+v, %v", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestAPIBaseline(t *testing.T) {
	const prev = "d71af2bb5308fc227503cb152efd3a246324107e"
	gitStub := func(tags string, peels map[string]string, failVerdict func([]string) bool) runner {
		return func(argv []string) (string, string, error) {
			if failVerdict != nil && failVerdict(argv) {
				return "", "boom", errors.New("exit status 1")
			}
			switch argv[0] {
			case "rev-parse":
				if argv[2] == "HEAD" {
					return shaFlagTest + "\n", "", nil
				}
				return peels[strings.TrimSuffix(argv[2], "^{commit}")] + "\n", "", nil
			case "rev-list":
				return prev + "\n" + shaFlagTest + "\n", "", nil
			case "tag":
				return tags, "", nil
			}
			return "", "", nil
		}
	}

	t.Run("prints the newest reachable tag that is not HEAD", func(t *testing.T) {
		stubRunners(t, gitStub("v0.4.2\nv0.4.1\n", map[string]string{"v0.4.2": shaFlagTest, "v0.4.1": prev}, nil), nil, nil, nil)
		var stdout, stderr bytes.Buffer
		if err := apiBaseline(".", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline: %v", err)
		}
		if stdout.String() != "v0.4.1\n" || stderr.String() != "" {
			t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
		}
	})

	t.Run("all tags on HEAD print nothing and note the skip", func(t *testing.T) {
		stubRunners(t, gitStub("v0.4.1\n", map[string]string{"v0.4.1": shaFlagTest}, nil), nil, nil, nil)
		var stdout, stderr bytes.Buffer
		if err := apiBaseline(".", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline: %v", err)
		}
		if stdout.String() != "" || !strings.Contains(stderr.String(), "skipped (no baseline to diff against)") {
			t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
		}
	})

	t.Run("a first release is noted without a baseline", func(t *testing.T) {
		stubRunners(t, gitStub("v0.4.3\n", map[string]string{"v0.4.3": shaFlagTest}, nil), nil, nil, nil)
		var stdout, stderr bytes.Buffer
		if err := apiBaseline(".", "v0.4.3", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline: %v", err)
		}
		if stdout.String() != "" || !strings.Contains(stderr.String(), "first release v0.4.3") {
			t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
		}
	})

	t.Run("a released module with an earlier tag on HEAD is refused", func(t *testing.T) {
		stubRunners(t, gitStub("v0.4.3\nv0.4.2\n", map[string]string{"v0.4.3": shaFlagTest, "v0.4.2": shaFlagTest}, nil), nil, nil, nil)
		var stdout, stderr bytes.Buffer
		err := apiBaseline(".", "v0.4.3", &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "without a baseline is refused") {
			t.Fatalf("released module without a baseline accepted: %v", err)
		}
	})

	t.Run("a release of another module is skipped", func(t *testing.T) {
		stubRunners(t, gitStub("", nil, nil), nil, nil, nil)
		var stdout, stderr bytes.Buffer
		if err := apiBaseline(".", "adapter/x/v0.1.0", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline: %v", err)
		}
		if stdout.String() != "" || !strings.Contains(stderr.String(), "skipped (no baseline to diff against)") {
			t.Fatalf("stdout = %q, stderr = %q", stdout.String(), stderr.String())
		}
	})

	t.Run("an adapter dir selects only its own tags", func(t *testing.T) {
		peels := map[string]string{"v0.4.2": shaFlagTest, "adapter/x/v0.1.1": prev}
		stubRunners(t, gitStub("v0.4.2\nadapter/x/v0.1.1\n", peels, nil), nil, nil, nil)
		var stdout, stderr bytes.Buffer
		if err := apiBaseline("adapter/x", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline: %v", err)
		}
		if stdout.String() != "adapter/x/v0.1.1\n" {
			t.Fatalf("stdout = %q", stdout.String())
		}
	})

	t.Run("a git failure is surfaced", func(t *testing.T) {
		fail := func(argv []string) bool { return argv[0] == "rev-list" }
		stubRunners(t, gitStub("", nil, fail), nil, nil, nil)
		var stdout, stderr bytes.Buffer
		err := apiBaseline(".", "", &stdout, &stderr)
		if err == nil || !strings.Contains(err.Error(), "read history of HEAD") {
			t.Fatalf("git failure not surfaced: %v", err)
		}
	})

	t.Run("a nested adapter dir is refused", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if err := apiBaseline("adapter/x/y", "", &stdout, &stderr); err == nil || !strings.Contains(err.Error(), "must be . or adapter/<name>") {
			t.Fatalf("nested dir accepted: %v", err)
		}
	})

	t.Run("lightweight local tag is skipped unless present on origin", func(t *testing.T) {
		stub := func(remoteOut string, remoteErr error) runner {
			return func(argv []string) (string, string, error) {
				switch argv[0] {
				case "rev-parse":
					if argv[2] == "HEAD" {
						return shaFlagTest + "\n", "", nil
					}
					return prev + "\n", "", nil
				case "rev-list":
					return prev + "\n" + shaFlagTest + "\n", "", nil
				case "tag":
					return "adapter/x/v0.1.0\tcommit\n", "", nil
				case "ls-remote":
					return remoteOut, "", remoteErr
				}
				return "", "", nil
			}
		}
		stubRunners(t, stub("", nil), nil, nil, nil)
		var stdout, stderr bytes.Buffer
		if err := apiBaseline("adapter/x", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline: %v", err)
		}
		if stdout.String() != "" {
			t.Fatalf("unpushed lightweight tag selected: stdout=%q", stdout.String())
		}
		stubRunners(t, stub("", errors.New("offline")), nil, nil, nil)
		stdout.Reset()
		stderr.Reset()
		if err := apiBaseline("adapter/x", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline offline: %v", err)
		}
		if stdout.String() != "" {
			t.Fatalf("offline lightweight tag selected: stdout=%q", stdout.String())
		}
		stubRunners(t, stub(prev+"\trefs/tags/adapter/x/v0.1.0\n", nil), nil, nil, nil)
		stdout.Reset()
		stderr.Reset()
		if err := apiBaseline("adapter/x", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline remote lightweight: %v", err)
		}
		if stdout.String() != "adapter/x/v0.1.0\n" {
			t.Fatalf("pushed lightweight tag skipped: stdout=%q", stdout.String())
		}
	})

	t.Run("disposable git repo ignores unpushed local lightweight tag", func(t *testing.T) {
		tmp := t.TempDir()
		origin := filepath.Join(tmp, "origin.git")
		repo := filepath.Join(tmp, "repo")
		gitExec := func(dir string, args ...string) string {
			t.Helper()
			cmd := exec.Command("git", args...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=test",
				"GIT_AUTHOR_EMAIL=test@example.invalid",
				"GIT_COMMITTER_NAME=test",
				"GIT_COMMITTER_EMAIL=test@example.invalid",
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("git %v: %v: %s", args, err, out)
			}
			return strings.TrimSpace(string(out))
		}
		gitExec(tmp, "init", "--bare", origin)
		gitExec(tmp, "clone", origin, repo)
		if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitExec(repo, "add", "a.txt")
		gitExec(repo, "commit", "-m", "init")
		gitExec(repo, "tag", "adapter/x/v0.1.0")
		if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitExec(repo, "add", "a.txt")
		gitExec(repo, "commit", "-m", "next")
		gitExec(repo, "push", "origin", "HEAD")

		before := gitExec(repo, "for-each-ref", "refs/tags")
		t.Chdir(repo)
		stubRunners(t, execRunner("git"), nil, nil, nil)

		var stdout, stderr bytes.Buffer
		if err := apiBaseline("adapter/x", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline: %v", err)
		}
		if stdout.String() != "" {
			t.Fatalf("unpushed lightweight tag affected baseline: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
		if after := gitExec(repo, "for-each-ref", "refs/tags"); after != before {
			t.Fatalf("local refs changed: before=%q after=%q", before, after)
		}
		gitExec(repo, "push", "origin", "refs/tags/adapter/x/v0.1.0")
		stdout.Reset()
		stderr.Reset()
		if err := apiBaseline("adapter/x", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline after push: %v", err)
		}
		if stdout.String() != "adapter/x/v0.1.0\n" {
			t.Fatalf("pushed lightweight tag not selected: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
		gitExec(repo, "tag", "-a", "-m", "annotated", "adapter/x/v0.2.0", "HEAD~1")
		stdout.Reset()
		stderr.Reset()
		if err := apiBaseline("adapter/x", "", &stdout, &stderr); err != nil {
			t.Fatalf("apiBaseline annotated: %v", err)
		}
		if stdout.String() != "adapter/x/v0.2.0\n" {
			t.Fatalf("local annotated tag not selected: stdout=%q stderr=%q", stdout.String(), stderr.String())
		}
	})
}

func TestDecideRelease(t *testing.T) {
	notes := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notes, []byte("Root note.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	peelOK := okRunner(shaFlagTest + "\trefs/tags/v0.4.0^{}\n")
	releaseJSON := func(body string, draft, prerelease bool) string {
		data, _ := json.Marshal(ghRelease{TagName: "v0.4.0", Draft: draft, Prerelease: prerelease, Body: body, HTMLURL: "https://example.test/rel"})
		return string(data)
	}

	t.Run("create when the release is absent", func(t *testing.T) {
		stubRunners(t, peelOK, failRunner("gh: Not Found (HTTP 404)"), nil, nil)
		action, err := decideRelease("owner/repo", "v0.4.0", shaFlagTest, notes)
		if err != nil || action != "create" {
			t.Fatalf("action=%q err=%v", action, err)
		}
	})

	t.Run("noop when the published release matches", func(t *testing.T) {
		stubRunners(t, peelOK, okRunner(releaseJSON("Root note.\n", false, false)), nil, nil)
		action, err := decideRelease("owner/repo", "v0.4.0", shaFlagTest, notes)
		if err != nil || action != "noop" {
			t.Fatalf("action=%q err=%v", action, err)
		}
	})

	t.Run("stop on any mismatch", func(t *testing.T) {
		cases := map[string]ghRelease{
			"draft":       {TagName: "v0.4.0", Draft: true, Body: "Root note.\n"},
			"prerelease":  {TagName: "v0.4.0", Prerelease: true, Body: "Root note.\n"},
			"wrong tag":   {TagName: "v0.3.0", Body: "Root note.\n"},
			"wrong notes": {TagName: "v0.4.0", Body: "Other body.\n"},
		}
		for name, rel := range cases {
			t.Run(name, func(t *testing.T) {
				data, _ := json.Marshal(rel)
				stubRunners(t, peelOK, okRunner(string(data)), nil, nil)
				action, err := decideRelease("owner/repo", "v0.4.0", shaFlagTest, notes)
				if err == nil || action != "" {
					t.Fatalf("mismatch %s accepted with action %q", name, action)
				}
				if !strings.Contains(err.Error(), "stop and inspect") {
					t.Fatalf("mismatch error names no inspection: %v", err)
				}
			})
		}
	})

	t.Run("the peeled remote ref is authoritative", func(t *testing.T) {
		other := okRunner("d71af2bb5308fc227503cb152efd3a246324107e\trefs/tags/v0.4.0^{}\n")
		stubRunners(t, other, failRunner("HTTP 502"), nil, nil)
		action, err := decideRelease("owner/repo", "v0.4.0", shaFlagTest, notes)
		if err == nil || action != "" || !strings.Contains(err.Error(), "peeled ref is authoritative") {
			t.Fatalf("peel mismatch not authoritative: action=%q err=%v", action, err)
		}
	})

	t.Run("fails closed on an absent remote tag", func(t *testing.T) {
		stubRunners(t, okRunner(""), nil, nil, nil)
		if _, err := decideRelease("owner/repo", "v0.4.0", shaFlagTest, notes); err == nil || !strings.Contains(err.Error(), "origin has no tag") {
			t.Fatalf("absent remote tag accepted: %v", err)
		}
	})

	t.Run("fails closed on lookup errors", func(t *testing.T) {
		stubRunners(t, peelOK, failRunner("HTTP 502"), nil, nil)
		if _, err := decideRelease("owner/repo", "v0.4.0", shaFlagTest, notes); err == nil || !strings.Contains(err.Error(), "failed closed") {
			t.Fatalf("lookup error not surfaced: %v", err)
		}
	})

	t.Run("fails closed on empty or missing notes", func(t *testing.T) {
		empty := filepath.Join(t.TempDir(), "empty.txt")
		if err := os.WriteFile(empty, []byte("   \n"), 0o644); err != nil {
			t.Fatal(err)
		}
		stubRunners(t, peelOK, nil, nil, nil)
		if _, err := decideRelease("owner/repo", "v0.4.0", shaFlagTest, empty); err == nil {
			t.Fatal("empty notes accepted")
		}
		if _, err := decideRelease("owner/repo", "v0.4.0", shaFlagTest, filepath.Join(t.TempDir(), "absent.txt")); err == nil {
			t.Fatal("missing notes accepted")
		}
	})
}

func TestGitHelpers(t *testing.T) {
	t.Run("peel returns the tagged commit", func(t *testing.T) {
		stubRunners(t, okRunner(shaFlagTest+"\n"), nil, nil, nil)
		sha, err := peelTag("v0.4.0")
		if err != nil || sha != shaFlagTest {
			t.Fatalf("peelTag = %q, %v", sha, err)
		}
	})

	t.Run("peel refuses a malformed tag before calling git", func(t *testing.T) {
		called := false
		stubRunners(t, func([]string) (string, string, error) { called = true; return "", "", nil }, nil, nil, nil)
		if _, err := peelTag("v1.2.3;rm -rf /"); err == nil || called {
			t.Fatalf("malformed tag reached git (called=%v): %v", called, err)
		}
	})

	t.Run("remote sha fails closed on an absent tag", func(t *testing.T) {
		stubRunners(t, okRunner(""), nil, nil, nil)
		if _, err := remoteTagSHA("v0.4.0"); err == nil || !strings.Contains(err.Error(), "origin has no tag") {
			t.Fatalf("absent remote tag accepted: %v", err)
		}
	})

	t.Run("remote sha parses the peeled field", func(t *testing.T) {
		stubRunners(t, okRunner(shaFlagTest+"\trefs/tags/v0.4.0^{}\n"), nil, nil, nil)
		sha, err := remoteTagSHA("v0.4.0")
		if err != nil || sha != shaFlagTest {
			t.Fatalf("remoteTagSHA = %q, %v", sha, err)
		}
	})

	t.Run("remote sha prefers the peeled row of an annotated tag", func(t *testing.T) {
		const peeled = "9c1f0d7a2b3e4f5a6b7c8d9e0f1a2b3c4d5e6f70"
		stubRunners(t, okRunner(shaFlagTest+"\trefs/tags/v0.4.0\n"+peeled+"\trefs/tags/v0.4.0^{}\n"), nil, nil, nil)
		sha, err := remoteTagSHA("v0.4.0")
		if err != nil || sha != peeled {
			t.Fatalf("remoteTagSHA = %q, %v", sha, err)
		}
	})

	t.Run("remote sha accepts a lightweight tag", func(t *testing.T) {
		stubRunners(t, okRunner(shaFlagTest+"\trefs/tags/v0.4.0\n"), nil, nil, nil)
		sha, err := remoteTagSHA("v0.4.0")
		if err != nil || sha != shaFlagTest {
			t.Fatalf("remoteTagSHA = %q, %v", sha, err)
		}
	})

	t.Run("on-master requires the commit on origin master", func(t *testing.T) {
		var calls []string
		git := func(argv []string) (string, string, error) {
			calls = append(calls, strings.Join(argv, " "))
			if argv[0] == "merge-base" {
				return "", "", errors.New("exit status 1")
			}
			return "", "", nil
		}
		stubRunners(t, git, nil, nil, nil)
		if err := requireCommitOnMaster(shaFlagTest); err == nil {
			t.Fatal("off-master commit accepted")
		}
		if len(calls) != 2 || !strings.HasPrefix(calls[0], "fetch origin master") {
			t.Fatalf("git calls wrong: %v", calls)
		}
	})
}

func TestWitness(t *testing.T) {
	fixture := func(t *testing.T) {
		t.Helper()
		root := t.TempDir()
		dir := filepath.Join(root, "adapter", "otel")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		goMod := "module github.com/victorzhuk/gohan/adapter/otel\n\ngo 1.27.1\n"
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(root)
	}
	otel := releaseTag{kind: "adapter", base: "otel", version: "v0.1.1"}

	t.Run("requires the exact PASS subject", func(t *testing.T) {
		fixture(t)
		pass := "adapter/otel PASS (github.com/victorzhuk/gohan/adapter/otel)\n"
		var got []string
		stubRunners(t, nil, nil, func(argv []string) (string, string, error) {
			got = argv
			return pass, "", nil
		}, nil)
		if err := runWitness(otel); err != nil {
			t.Fatalf("runWitness: %v", err)
		}
		want := []string{"adapters-verify", "--", "-mod", "adapter/otel"}
		if !slices.Equal(got, want) {
			t.Fatalf("just argv = %q, want %q", got, want)
		}
	})

	t.Run("refuses a PASS subject naming another module", func(t *testing.T) {
		fixture(t)
		stubRunners(t, nil, nil, okRunner("adapter/otel PASS (adapter/other)\n"), nil)
		err := runWitness(otel)
		if err == nil || !strings.Contains(err.Error(), "go.mod declares") {
			t.Fatalf("wrong PASS subject accepted: %v", err)
		}
	})

	t.Run("refuses a green run without a PASS subject", func(t *testing.T) {
		fixture(t)
		stubRunners(t, nil, nil, okRunner("adapter/otel UNVERIFIED\n"), nil)
		if err := runWitness(otel); err == nil {
			t.Fatal("run without a PASS subject accepted")
		}
	})

	t.Run("refuses a failed verification", func(t *testing.T) {
		fixture(t)
		stubRunners(t, nil, nil, failRunner("verify failed"), nil)
		if err := runWitness(otel); err == nil {
			t.Fatal("failed just accepted")
		}
	})

	t.Run("refuses a root tag", func(t *testing.T) {
		fixture(t)
		pass := "adapter/otel PASS (github.com/victorzhuk/gohan/adapter/otel)\n"
		stubRunners(t, nil, nil, okRunner(pass), nil)
		if err := runWitness(releaseTag{kind: "root", version: "v0.4.0"}); err == nil {
			t.Fatal("root tag accepted by witness")
		}
	})
}

func TestResolveRepo(t *testing.T) {
	t.Setenv("GITHUB_REPOSITORY", "")
	if _, err := resolveRepo(""); err == nil {
		t.Fatal("missing repository accepted")
	}
	if repo, err := resolveRepo("owner/repo"); err != nil || repo != "owner/repo" {
		t.Fatalf("resolveRepo = %q, %v", repo, err)
	}
	t.Setenv("GITHUB_REPOSITORY", "env/repo")
	if repo, err := resolveRepo(""); err != nil || repo != "env/repo" {
		t.Fatalf("resolveRepo = %q, %v", repo, err)
	}
}

func TestRunDispatch(t *testing.T) {
	stubRunners(t, nil, nil, nil, okRunner(testInventory))
	var stdout bytes.Buffer
	if err := run([]string{"validate", "--tag", "adapter/otel/v0.1.1"}, &stdout); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if strings.TrimSpace(stdout.String()) != "adapter" {
		t.Fatalf("validate printed %q", stdout.String())
	}
	if err := run([]string{"validate", "--tag", "adapter/otel/v0.1.1"}, errWriter{}); err == nil {
		t.Fatal("validate with a failing writer accepted")
	}
	stdout.Reset()
	if err := run([]string{"bogus"}, &stdout); err == nil {
		t.Fatal("unknown subcommand accepted")
	}
	stubRunners(t, failRunner("no git"), nil, nil, okRunner(testInventory))
	if err := run([]string{"peel", "--tag", "v0.4.0"}, &stdout); err == nil {
		t.Fatal("peel with a failing git runner must fail")
	}
	if err := run([]string{"ci-gate", "--sha", "nothex"}, &stdout); err == nil {
		t.Fatal("ci-gate without a sha must fail")
	}
	if err := run([]string{}, &stdout); err == nil {
		t.Fatal("empty invocation accepted")
	}
	notes := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(notes, []byte("Root note.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stubRunners(t,
		okRunner(shaFlagTest+"\trefs/tags/v0.4.0^{}\n"),
		failRunner("gh: Not Found (HTTP 404)"),
		nil,
		okRunner(testInventory),
	)
	if err := run([]string{"accept", "--repo", "owner/repo", "--tag", "v0.4.0", "--sha", shaFlagTest, "--notes", notes}, errWriter{}); err == nil {
		t.Fatal("accept with a failing writer accepted")
	}
}
