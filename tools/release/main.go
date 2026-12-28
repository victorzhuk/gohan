// Command release implements the read-only release gate used by
// .github/workflows/release.yml: tag validation, tag peeling against origin,
// the ci.yml run and job gate, release-note extraction, the adapter
// conformance witness and release creation or retry acceptance. It never
// creates, moves or deletes a tag; the workflow calls gh release create.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	ciWorkflowFile = "ci.yml"
	ciBranch       = "master"
	rootModulePath = "github.com/victorzhuk/gohan"
	changelogPath  = "CHANGELOG.md"
	maxAPIPages    = 10
)

// requiredJobs is the ci.yml job set a tagged commit must show green on a
// completed push run of origin/master. bench is PR-only and stays out.
var requiredJobs = []string{"spec", "lint", "test", "security", "api-check", "release-verify"}

var (
	versionRe = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	shaRe     = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
)

// moduleLimitations carries the release-note limitation lines for modules
// whose conformance witness does not cover live transport.
var moduleLimitations = map[string]string{
	"jev": "The Jev conformance witness runs offline against a recorded transcript; live transport is not covered by this release.",
}

type releaseTag struct {
	kind    string // "root" or "adapter"
	base    string // adapter directory base name, empty for root
	version string // "v0.4.0"
}

func (t releaseTag) module() string {
	if t.kind == "root" {
		return rootModulePath
	}
	return rootModulePath + "/adapter/" + t.base
}

func (t releaseTag) changelogVersion() string {
	return strings.TrimPrefix(t.version, "v")
}

func parseTag(tag string) (releaseTag, error) {
	if strings.HasPrefix(tag, "adapter/") {
		base, version, ok := strings.Cut(strings.TrimPrefix(tag, "adapter/"), "/")
		if !ok || base == "" || strings.Contains(base, "/") {
			return releaseTag{}, fmt.Errorf("tag %q is not of the form adapter/<name>/vMAJOR.MINOR.PATCH", tag)
		}
		if !versionRe.MatchString(version) {
			return releaseTag{}, fmt.Errorf("tag %q does not end in a stable numeric vMAJOR.MINOR.PATCH version", tag)
		}
		return releaseTag{kind: "adapter", base: base, version: version}, nil
	}
	if versionRe.MatchString(tag) {
		return releaseTag{kind: "root", version: tag}, nil
	}
	return releaseTag{}, fmt.Errorf("tag %q is not a stable numeric vMAJOR.MINOR.PATCH version", tag)
}

// taggedCommit is one stable tag and the commit it peels to.
type taggedCommit struct {
	tag    string
	commit string
}

// pickBaseline returns the first candidate whose commit is reachable from
// HEAD and is not HEAD itself. Candidates arrive in version-descending
// order, so the first match is the newest usable baseline.
func pickBaseline(candidates []taggedCommit, head string, ancestors map[string]bool) (taggedCommit, bool) {
	for _, c := range candidates {
		if c.commit != head && ancestors[c.commit] {
			return c, true
		}
	}
	return taggedCommit{}, false
}

// apiBaseline prints the module's newest stable tag that is reachable from
// HEAD and does not point at HEAD, so a release never compares a commit with
// itself and a tag on a later commit is never a baseline. It prints nothing
// and notes on stderr when no baseline exists. A release run refuses when its
// own module has tags but none qualifies, and notes a first release.
func apiBaseline(dir, release string, stdout, stderr io.Writer) error {
	dir = filepath.ToSlash(filepath.Clean(dir))
	base := strings.TrimPrefix(dir, "adapter/")
	if dir != "." && (base == dir || base == "" || strings.Contains(base, "/")) {
		return fmt.Errorf("--dir %q must be . or adapter/<name>", dir)
	}
	mod := rootModulePath
	if dir != "." {
		mod = rootModulePath + "/" + dir
	}
	headOut, headErrOut, err := runGit([]string{"rev-parse", "--verify", "HEAD"})
	if err != nil {
		return fmt.Errorf("git rev-parse for HEAD: %w: %s", err, strings.TrimSpace(headErrOut))
	}
	head := strings.TrimSpace(headOut)
	if head == "" {
		return fmt.Errorf("git rev-parse for HEAD returned %q", headOut)
	}
	history, historyErr, err := runGit([]string{"rev-list", "HEAD"})
	if err != nil {
		return fmt.Errorf("read history of HEAD: %w: %s", err, strings.TrimSpace(historyErr))
	}
	ancestors := make(map[string]bool)
	for _, line := range strings.Split(history, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			ancestors[line] = true
		}
	}
	tagsOut, tagsErr, err := runGit([]string{"tag", "--list", "--sort=-v:refname", "--format=%(refname:short)\t%(objecttype)"})
	if err != nil {
		return fmt.Errorf("list tags: %w: %s", err, strings.TrimSpace(tagsErr))
	}
	var candidates []taggedCommit
	var moduleTags []string
	for _, line := range strings.Split(tagsOut, "\n") {
		if line == "" {
			continue
		}
		tag, objType, hasType := strings.Cut(line, "\t")
		t, err := parseTag(tag)
		if err != nil || !tagInModule(t, dir, base) {
			continue
		}
		if hasType && objType != "tag" && !remoteTagExists(tag) {
			continue
		}
		moduleTags = append(moduleTags, tag)
		peeled, peelErrOut, err := runGit([]string{"rev-parse", "--verify", tag + "^{commit}"})
		if err != nil {
			return fmt.Errorf("peel tag %s: %w: %s", tag, err, strings.TrimSpace(peelErrOut))
		}
		commit := strings.TrimSpace(peeled)
		if commit == "" {
			return fmt.Errorf("git rev-parse for %s returned %q", tag, peeled)
		}
		candidates = append(candidates, taggedCommit{tag: tag, commit: commit})
	}
	if baseline, ok := pickBaseline(candidates, head, ancestors); ok {
		_, err := fmt.Fprintln(stdout, baseline.tag)
		return err
	}
	releasing := false
	if t, err := parseTag(release); err == nil && tagInModule(t, dir, base) {
		releasing = true
	}
	if !releasing {
		_, err := fmt.Fprintf(stderr, "%s: no stable tag precedes HEAD, skipped (no baseline to diff against)\n", mod)
		return err
	}
	if len(moduleTags) == 1 && moduleTags[0] == release {
		_, err := fmt.Fprintf(stderr, "%s: first release %s, no earlier stable tag\n", mod, release)
		return err
	}
	return fmt.Errorf("%s: no stable tag precedes HEAD; releasing %s without a baseline is refused", mod, release)
}

func remoteTagExists(tag string) bool {
	stdout, _, err := runGit([]string{"ls-remote", "--tags", "origin", "refs/tags/" + tag})
	if err != nil {
		return false
	}
	want := "refs/tags/" + tag
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[1] == want {
			return true
		}
	}
	return false
}

// tagInModule reports whether the tag names the module in dir.
func tagInModule(t releaseTag, dir, base string) bool {
	if dir == "." {
		return t.kind == "root"
	}
	return t.kind == "adapter" && t.base == base
}

type runner func(argv []string) (stdout string, stderr string, err error)

var (
	runGit  runner = execRunner("git")
	runGh   runner = execRunner("gh")
	runTask runner = execRunner("task")
	runGo   runner = execRunner("go")
)

func execRunner(name string) runner {
	return func(argv []string) (string, string, error) {
		cmd := exec.Command(name, argv...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}
}

type inventoryEntry struct {
	base      string
	status    string
	witnesses []string
}

// releaseInventory reads the release inventory from the existing verifier;
// it is the single source of eligible adapter module names and witnesses.
func releaseInventory() ([]inventoryEntry, error) {
	stdout, stderr, err := runGo([]string{"run", "./tools/adapterverify", "-list"})
	if err != nil {
		return nil, fmt.Errorf("read release inventory from tools/adapterverify: %w: %s", err, strings.TrimSpace(stderr))
	}
	entries, err := parseInventory(stdout)
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("release inventory from tools/adapterverify is empty")
	}
	return entries, nil
}

func parseInventory(stdout string) ([]inventoryEntry, error) {
	var entries []inventoryEntry
	for _, line := range strings.Split(stdout, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || !strings.HasPrefix(fields[0], "adapter/") {
			return nil, fmt.Errorf("cannot parse inventory line %q", line)
		}
		rest := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), fields[0]))
		tokens := strings.Fields(rest)
		witnessField := tokens[len(tokens)-1]
		status := strings.TrimSpace(strings.TrimSuffix(rest, witnessField))
		entry := inventoryEntry{base: strings.TrimPrefix(fields[0], "adapter/"), status: status}
		if witnessField != "-" {
			entry.witnesses = strings.Split(witnessField, ",")
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// validateTag accepts a syntactically stable tag and, for adapter tags, a
// module the verifier reports as release-eligible.
func validateTag(tag string) (releaseTag, error) {
	t, err := parseTag(tag)
	if err != nil {
		return t, err
	}
	if t.kind == "root" {
		return t, nil
	}
	entries, err := releaseInventory()
	if err != nil {
		return t, err
	}
	for _, e := range entries {
		if e.base != t.base {
			continue
		}
		if e.status != "eligible" {
			return t, fmt.Errorf("adapter/%s is %s in the release inventory; a release tag requires an eligible module", t.base, e.status)
		}
		return t, nil
	}
	return t, fmt.Errorf("adapter/%s is not in the release inventory; refusing tag %s", t.base, tag)
}

func peelTag(tag string) (string, error) {
	if _, err := parseTag(tag); err != nil {
		return "", err
	}
	stdout, stderr, err := runGit([]string{"rev-parse", "--verify", tag + "^{commit}"})
	if err != nil {
		return "", fmt.Errorf("peel tag %s locally: %w: %s", tag, err, strings.TrimSpace(stderr))
	}
	sha := strings.TrimSpace(stdout)
	if !shaRe.MatchString(sha) {
		return "", fmt.Errorf("git rev-parse for %s returned %q", tag, sha)
	}
	return sha, nil
}

// remoteTagSHA peels the tag as it exists on origin; an absent tag fails
// closed instead of relying on --verify-tag alone. A lightweight tag has no
// peeled row, so the direct row is accepted too.
func remoteTagSHA(tag string) (string, error) {
	if _, err := parseTag(tag); err != nil {
		return "", err
	}
	stdout, stderr, err := runGit([]string{"ls-remote", "origin", "refs/tags/" + tag, "refs/tags/" + tag + "^{}"})
	if err != nil {
		return "", fmt.Errorf("remote tag lookup for %s failed closed: %w: %s", tag, err, strings.TrimSpace(stderr))
	}
	var direct, peeled string
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		switch fields[1] {
		case "refs/tags/" + tag:
			direct = fields[0]
		case "refs/tags/" + tag + "^{}":
			peeled = fields[0]
		}
	}
	sha := peeled
	if sha == "" {
		sha = direct
	}
	if sha == "" {
		return "", fmt.Errorf("origin has no tag %s; refusing to publish", tag)
	}
	if !shaRe.MatchString(sha) {
		return "", fmt.Errorf("git ls-remote for %s returned %q", tag, sha)
	}
	return sha, nil
}

func requireCommitOnMaster(sha string) error {
	if _, stderr, err := runGit([]string{"fetch", "origin", ciBranch}); err != nil {
		return fmt.Errorf("fetch origin %s failed closed: %w: %s", ciBranch, err, strings.TrimSpace(stderr))
	}
	if _, _, err := runGit([]string{"merge-base", "--is-ancestor", sha, "origin/" + ciBranch}); err != nil {
		return fmt.Errorf("tagged commit %s is not on origin/%s; refusing to release", sha, ciBranch)
	}
	return nil
}

// readAdapterModule returns the module path declared by adapter/<base>.
func readAdapterModule(root, base string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "adapter", base, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("read adapter/%s/go.mod: %w", base, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 2 && fields[0] == "module" {
			return fields[1], nil
		}
	}
	return "", fmt.Errorf("adapter/%s/go.mod declares no module path", base)
}

// runWitness verifies the adapter through the existing verifier and requires
// the exact PASS subject naming the adapter's declared module.
func runWitness(t releaseTag) error {
	if t.kind != "adapter" {
		return fmt.Errorf("witness applies to adapter tags only, got %q", t.version)
	}
	argv := []string{"adapters:verify", "--", "-mod", "adapter/" + t.base}
	stdout, stderr, err := runTask(argv)
	fmt.Print(stdout)
	fmt.Fprint(os.Stderr, stderr)
	if err != nil {
		return fmt.Errorf("task %s failed: %w", strings.Join(argv, " "), err)
	}
	module, err := readAdapterModule(".", t.base)
	if err != nil {
		return err
	}
	subject := regexp.MustCompile(`(?m)^adapter/` + regexp.QuoteMeta(t.base) + ` PASS \((\S+)\)$`)
	match := subject.FindStringSubmatch(stdout + stderr)
	if match == nil {
		return fmt.Errorf("adapter/%s verification completed without the exact PASS subject; refusing release", t.base)
	}
	if match[1] != module {
		return fmt.Errorf("adapter/%s verification passed for %q but go.mod declares %q; refusing release", t.base, match[1], module)
	}
	fmt.Printf("witness: %s\n", match[0])
	return nil
}

func extractRootNotes(changelog, version string) (string, error) {
	sectionRe := regexp.MustCompile(`^## \[` + regexp.QuoteMeta(version) + `\] - [0-9]{4}-[0-9]{2}-[0-9]{2}$`)
	rootRe := regexp.MustCompile(`^### Root module$`)
	stopRe := regexp.MustCompile(`^### |^## `)
	lines := strings.Split(changelog, "\n")
	sectionStart := -1
	for i, line := range lines {
		if sectionRe.MatchString(line) {
			sectionStart = i
			break
		}
	}
	if sectionStart < 0 {
		return "", fmt.Errorf("%s has no %s release section", changelogPath, version)
	}
	sectionEnd := len(lines)
	for i := sectionStart + 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], "## ") {
			sectionEnd = i
			break
		}
	}
	rootStart := -1
	for i := sectionStart + 1; i < sectionEnd; i++ {
		if rootRe.MatchString(lines[i]) {
			rootStart = i
			break
		}
	}
	if rootStart < 0 {
		return "", fmt.Errorf("%s release %s has no Root module subsection", changelogPath, version)
	}
	var body []string
	for i := rootStart + 1; i < sectionEnd; i++ {
		if stopRe.MatchString(lines[i]) {
			break
		}
		body = append(body, lines[i])
	}
	notes := strings.Trim(strings.Join(body, "\n"), "\n")
	if strings.TrimSpace(notes) == "" {
		return "", fmt.Errorf("%s release %s Root module subsection is empty", changelogPath, version)
	}
	return notes, nil
}

func adapterRootPin(root, base string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "adapter", base, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("read adapter/%s/go.mod: %w", base, err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) == 0 || strings.HasPrefix(fields[0], "//") {
			continue
		}
		switch {
		case fields[0] == "require" && len(fields) >= 3 && fields[1] == rootModulePath:
			return fields[2], nil
		case fields[0] == rootModulePath && len(fields) >= 2:
			return fields[1], nil
		}
	}
	return "", fmt.Errorf("adapter/%s/go.mod has no %s require line", base, rootModulePath)
}

func assembleAdapterNotes(root string, t releaseTag, witnesses []string) (string, error) {
	pin, err := adapterRootPin(root, t.base)
	if err != nil {
		return "", err
	}
	if !versionRe.MatchString(pin) {
		return "", fmt.Errorf("adapter/%s pins root %q, which is not a stable numeric version", t.base, pin)
	}
	scope := "full adapter verification suite"
	if len(witnesses) > 0 {
		scope = strings.Join(witnesses, ", ")
	}
	limitation, ok := moduleLimitations[t.base]
	if !ok {
		limitation = "None recorded for this release."
	}
	return fmt.Sprintf(`%s %s

- Module: %s
- Tag: %s
- Root pin: %s %s
- Conformance scope: %s

Verified with `+"`task adapters:verify -- -mod adapter/%s`"+` at this tag. Install from an existing Go module:

    go get %s@%s

The adapter requires the pinned root framework version. Integration changes for this release are documented in the `+"`Integrations (separate modules)`"+` section of `+"`CHANGELOG.md`"+`.

Limitations: %s
`,
		t.module(), t.version,
		t.module(),
		t.version,
		rootModulePath, pin,
		scope,
		t.base,
		t.module(), t.version,
		limitation,
	), nil
}

type ghRun struct {
	ID         int64   `json:"id"`
	Event      string  `json:"event"`
	Status     string  `json:"status"`
	Conclusion *string `json:"conclusion"`
	HeadBranch string  `json:"head_branch"`
	HeadSHA    string  `json:"head_sha"`
	Path       string  `json:"path"`
	HTMLURL    string  `json:"html_url"`
	RunAttempt int     `json:"run_attempt"`
}

type runsResponse struct {
	TotalCount   int     `json:"total_count"`
	WorkflowRuns []ghRun `json:"workflow_runs"`
}

type ghJob struct {
	ID         int64   `json:"id"`
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	Conclusion *string `json:"conclusion"`
	HeadBranch string  `json:"head_branch"`
	HeadSHA    string  `json:"head_sha"`
	HTMLURL    string  `json:"html_url"`
}

type jobsResponse struct {
	TotalCount int     `json:"total_count"`
	Jobs       []ghJob `json:"jobs"`
}

func resolveRepo(repo string) (string, error) {
	if repo == "" {
		repo = os.Getenv("GITHUB_REPOSITORY")
	}
	if repo == "" || !strings.Contains(repo, "/") {
		return "", fmt.Errorf("release gate needs --repo owner/name or GITHUB_REPOSITORY")
	}
	return repo, nil
}

// ciGate requires a completed, successful push run of ci.yml for the exact
// commit on master and checks that run's recorded Actions attempt job list,
// so a run without the required jobs never passes. The gate reads the run
// evidence at decision time and re-reads the run after its jobs: a re-run
// that starts in between, or that turns a required job red, fails the next
// release check.
func ciGate(repo, sha string) error {
	repo, err := resolveRepo(repo)
	if err != nil {
		return err
	}
	if !shaRe.MatchString(sha) {
		return fmt.Errorf("ci gate needs the exact tagged commit sha, got %q", sha)
	}
	var matches []ghRun
	for page := 1; page <= maxAPIPages; page++ {
		query := fmt.Sprintf("repos/%s/actions/workflows/%s/runs?head_sha=%s&event=push&per_page=100&page=%d", repo, ciWorkflowFile, sha, page)
		stdout, stderr, err := runGh([]string{"api", query})
		if err != nil {
			return fmt.Errorf("ci run lookup failed closed: %w: %s", err, strings.TrimSpace(stderr))
		}
		var resp runsResponse
		if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
			return fmt.Errorf("decode ci runs response: %w", err)
		}
		for _, r := range resp.WorkflowRuns {
			if r.Path != ".github/workflows/"+ciWorkflowFile ||
				r.HeadBranch != ciBranch || r.HeadSHA != sha ||
				r.Event != "push" || r.Status != "completed" ||
				r.Conclusion == nil || *r.Conclusion != "success" {
				continue
			}
			matches = append(matches, r)
		}
		if len(resp.WorkflowRuns) < 100 {
			break
		}
	}
	if len(matches) == 0 {
		return fmt.Errorf("no completed successful push run of %s on %s for commit %s; refusing to release", ciWorkflowFile, ciBranch, shortSHA(sha))
	}
	for _, r := range matches {
		if err := requireRunJobs(repo, r, sha); err != nil {
			return err
		}
	}
	fmt.Printf("ci gate: %d push run(s) of %s for %s on %s show the required jobs green\n", len(matches), ciWorkflowFile, shortSHA(sha), ciBranch)
	return nil
}

// readRun re-reads one run, so a re-run that started while its jobs were
// read is refused instead of trusted.
func readRun(repo string, id int64) (ghRun, error) {
	stdout, stderr, err := runGh([]string{"api", fmt.Sprintf("repos/%s/actions/runs/%d", repo, id)})
	if err != nil {
		return ghRun{}, fmt.Errorf("run %d lookup failed closed: %w: %s", id, err, strings.TrimSpace(stderr))
	}
	var r ghRun
	if err := json.Unmarshal([]byte(stdout), &r); err != nil {
		return ghRun{}, fmt.Errorf("decode run %d: %w", id, err)
	}
	return r, nil
}

// requireRunJobs checks the run's recorded attempt through the
// attempt-scoped jobs endpoint: every job must belong to the exact commit
// and branch, and every required job must be a completed success. It
// re-reads the run afterwards and refuses a changed attempt, status or
// conclusion.
func requireRunJobs(repo string, r ghRun, sha string) error {
	if r.RunAttempt < 1 {
		return fmt.Errorf("run %d reports no Actions attempt number; refusing to treat the job list as attempt evidence", r.ID)
	}
	var jobs []ghJob
	for page := 1; page <= maxAPIPages; page++ {
		query := fmt.Sprintf("repos/%s/actions/runs/%d/attempts/%d/jobs?per_page=100&page=%d", repo, r.ID, r.RunAttempt, page)
		stdout, stderr, err := runGh([]string{"api", query})
		if err != nil {
			return fmt.Errorf("jobs lookup for run %d failed closed: %w: %s", r.ID, err, strings.TrimSpace(stderr))
		}
		var resp jobsResponse
		if err := json.Unmarshal([]byte(stdout), &resp); err != nil {
			return fmt.Errorf("decode jobs response for run %d: %w", r.ID, err)
		}
		jobs = append(jobs, resp.Jobs...)
		if len(resp.Jobs) < 100 {
			break
		}
	}
	after, err := readRun(repo, r.ID)
	if err != nil {
		return err
	}
	if after.RunAttempt != r.RunAttempt || after.Status != "completed" || after.Conclusion == nil || *after.Conclusion != "success" {
		return fmt.Errorf("run %d changed from attempt %d to attempt %d (%s/%s) while its jobs were read; refusing to release", r.ID, r.RunAttempt, after.RunAttempt, after.Status, deref(after.Conclusion))
	}
	byName := make(map[string]ghJob, len(jobs))
	for _, j := range jobs {
		if j.HeadSHA != sha || j.HeadBranch != ciBranch {
			return fmt.Errorf("run %d job %q reports commit %s on %s; expected %s on %s", r.ID, j.Name, shortSHA(j.HeadSHA), j.HeadBranch, shortSHA(sha), ciBranch)
		}
		byName[j.Name] = j
	}
	var missing, unsuccessful []string
	for _, name := range requiredJobs {
		j, ok := byName[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		if j.Status != "completed" || j.Conclusion == nil || *j.Conclusion != "success" {
			unsuccessful = append(unsuccessful, fmt.Sprintf("%s=%s/%s", name, j.Status, deref(j.Conclusion)))
		}
	}
	if len(missing) > 0 || len(unsuccessful) > 0 {
		return fmt.Errorf("run %d (%s) is not releasable: missing required jobs %v; not completed successes: %v", r.ID, r.HTMLURL, missing, unsuccessful)
	}
	return nil
}

type ghRelease struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
	Body       string `json:"body"`
	HTMLURL    string `json:"html_url"`
}

// decideRelease peels the remote tag fresh and looks up the release for the
// tag. The peeled remote ref is authoritative for the released commit;
// target_commitish is unused by GitHub once the tag exists. It returns
// "create" when no release exists, "noop" when an existing published
// release matches the candidate, and an error on any mismatch or on lookup
// failure.
func decideRelease(repo, tag, sha, notesPath string) (string, error) {
	repo, err := resolveRepo(repo)
	if err != nil {
		return "", err
	}
	if !shaRe.MatchString(sha) {
		return "", fmt.Errorf("release acceptance needs the exact tagged commit sha, got %q", sha)
	}
	notes, err := os.ReadFile(notesPath)
	if err != nil {
		return "", fmt.Errorf("read notes: %w", err)
	}
	if strings.TrimSpace(string(notes)) == "" {
		return "", fmt.Errorf("release notes %s are empty", notesPath)
	}
	remote, err := remoteTagSHA(tag)
	if err != nil {
		return "", err
	}
	if remote != sha {
		return "", fmt.Errorf("origin tag %s peels to %s, not the candidate commit %s; the peeled ref is authoritative; stop and inspect before retrying", tag, remote, sha)
	}
	stdout, stderr, err := runGh([]string{"api", fmt.Sprintf("repos/%s/releases/tags/%s", repo, tag)})
	if err != nil {
		if strings.Contains(stderr, "HTTP 404") {
			return "create", nil
		}
		return "", fmt.Errorf("release lookup for %s failed closed: %w: %s", tag, err, strings.TrimSpace(stderr))
	}
	var rel ghRelease
	if err := json.Unmarshal([]byte(stdout), &rel); err != nil {
		return "", fmt.Errorf("decode release response for %s: %w", tag, err)
	}
	var problems []string
	if rel.Draft {
		problems = append(problems, "the existing release is a draft")
	}
	if rel.Prerelease {
		problems = append(problems, "the existing release is marked prerelease")
	}
	if rel.TagName != tag {
		problems = append(problems, fmt.Sprintf("existing release tag_name is %q", rel.TagName))
	}
	if rel.Body != string(notes) {
		problems = append(problems, fmt.Sprintf("existing release body differs from the extracted notes (%d vs %d bytes)", len(rel.Body), len(notes)))
	}
	if len(problems) > 0 {
		return "", fmt.Errorf("release %s exists at %s and does not match this candidate: %s; stop and inspect before retrying", tag, rel.HTMLURL, strings.Join(problems, "; "))
	}
	return "noop", nil
}

func deref(s *string) string {
	if s == nil {
		return "none"
	}
	return *s
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func writeNotes(tagFlag, outFlag string, stdout io.Writer) error {
	t, err := parseTag(tagFlag)
	if err != nil {
		return err
	}
	var notes string
	switch t.kind {
	case "root":
		data, err := os.ReadFile(changelogPath)
		if err != nil {
			return fmt.Errorf("read %s: %w", changelogPath, err)
		}
		notes, err = extractRootNotes(string(data), t.changelogVersion())
		if err != nil {
			return err
		}
	default:
		entries, err := releaseInventory()
		if err != nil {
			return err
		}
		var witnesses []string
		found := false
		for _, e := range entries {
			if e.base != t.base {
				continue
			}
			found = true
			if e.status != "eligible" {
				return fmt.Errorf("adapter/%s is %s in the release inventory; refusing release notes", t.base, e.status)
			}
			witnesses = e.witnesses
			break
		}
		if !found {
			return fmt.Errorf("adapter/%s is not in the release inventory; refusing release notes", t.base)
		}
		notes, err = assembleAdapterNotes(".", t, witnesses)
		if err != nil {
			return err
		}
	}
	if outFlag == "" {
		if _, err := fmt.Fprint(stdout, notes); err != nil {
			return err
		}
		return nil
	}
	if err := os.WriteFile(outFlag, []byte(notes), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", outFlag, err)
	}
	if _, err := fmt.Fprintf(stdout, "notes: wrote %d bytes to %s\n", len(notes), outFlag); err != nil {
		return err
	}
	return nil
}

func run(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: release <validate|peel|remote-sha|on-master|witness|notes|ci-gate|accept|api-baseline> [flags]")
	}
	cmd, rest := args[0], args[1:]
	fs := flag.NewFlagSet("release "+cmd, flag.ContinueOnError)
	dirFlag := fs.String("dir", ".", "module directory inside the repository (api-baseline)")
	tagFlag := fs.String("tag", "", "release tag to operate on")
	shaFlag := fs.String("sha", "", "tagged commit sha")
	repoFlag := fs.String("repo", "", "owner/name repository (default GITHUB_REPOSITORY)")
	outFlag := fs.String("out", "", "write notes to this path instead of stdout")
	notesFlag := fs.String("notes", "", "path of the extracted notes file")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	switch cmd {
	case "validate":
		t, err := validateTag(*tagFlag)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(stdout, t.kind); err != nil {
			return err
		}
	case "peel":
		sha, err := peelTag(*tagFlag)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(stdout, sha); err != nil {
			return err
		}
	case "remote-sha":
		sha, err := remoteTagSHA(*tagFlag)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(stdout, sha); err != nil {
			return err
		}
	case "on-master":
		if !shaRe.MatchString(*shaFlag) {
			return fmt.Errorf("on-master needs the exact tagged commit sha, got %q", *shaFlag)
		}
		return requireCommitOnMaster(*shaFlag)
	case "witness":
		t, err := parseTag(*tagFlag)
		if err != nil {
			return err
		}
		return runWitness(t)
	case "notes":
		return writeNotes(*tagFlag, *outFlag, stdout)
	case "ci-gate":
		return ciGate(*repoFlag, *shaFlag)
	case "api-baseline":
		return apiBaseline(*dirFlag, *tagFlag, stdout, os.Stderr)
	case "accept":
		action, err := decideRelease(*repoFlag, *tagFlag, *shaFlag, *notesFlag)
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(stdout, action); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown subcommand %q", cmd)
	}
	return nil
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}
