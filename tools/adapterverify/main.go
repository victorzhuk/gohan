// Command adapterverify verifies release readiness of the adapter modules
// from isolated copies. The release inventory must name every adapter
// module: release-eligible modules run the full pipeline, the default sweep
// lists pending and blocked modules as SKIP and reports the result
// incomplete, an explicit -mod request for such a module reports UNVERIFIED
// and fails, and -list prints the inventory without verifying. A local tag
// is not publication evidence and never promotes a module. For every
// release-eligible module it
// copies the directory out of the
// repository, refuses any replace directive and any root requirement other
// than the module's expected published version of github.com/victorzhuk/gohan,
// requires a clean go mod tidy
// -diff, downloads and verifies the declared published dependencies with
// default checksum verification, builds the module and runs its conformance
// tests (never in short mode, with -tags full for PostgreSQL and Redis) with
// GOWORK=off. It parses the go test -json events and fails unless every
// required conformance entry point was observed passing. It is
// verification-only: it never creates a tag, a release or a publication.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

const rootModulePath = "github.com/victorzhuk/gohan"

// httpapiPendingTag is the root release expected to ship httpapi's
// generated server contracts. The module stays pending until a separately
// verified published root at that version exists; the pin and the pending
// status move together.
const httpapiPendingTag = "v0.4.0"

// moduleStatus records where an adapter module stands on the release path;
// the zero value is release-eligible, meaning the module is verified in full
// and any failure fails the run.
type moduleStatus struct {
	kind   statusKind
	reason string
}

type statusKind int

const (
	statusEligible statusKind = iota
	statusPending
	statusBlocked
)

func (s moduleStatus) String() string {
	switch s.kind {
	case statusPending:
		return "pending:" + s.reason
	case statusBlocked:
		return "blocked:" + s.reason
	default:
		return "eligible"
	}
}

// moduleStatuses is the release inventory. Every adapter module must appear
// exactly once: a module on disk without an entry here fails the run as
// unknown, and a release-eligible module without witnesses fails the run.
var moduleStatuses = map[string]moduleStatus{
	"adkgo":       {kind: statusPending, reason: "root v0.2.0 lacks gohan.WithLimitBaseline and types.RunInfo.DefinitionVersion"},
	"agui":        {kind: statusPending, reason: "root v0.3.0 lacks types.EventMeta.ChildRunID, types.AssistantMessage.MessageID, gohan.MetaStream"},
	"anthropic":   {kind: statusPending, reason: "root v0.2.0 lacks adapter/internal/sse and types.ParseRetryAfter"},
	"cel":         {kind: statusPending, reason: "root v0.2.0 lacks core/flowdef"},
	"docker":      {kind: statusPending, reason: "root v0.2.0 lacks types.DeniedAddress"},
	"e2b":         {kind: statusBlocked, reason: "needs a live E2B cloud credential (E2B_API_KEY) and network transport"},
	"eino":        {kind: statusPending, reason: "root v0.2.0 lacks gohan.WithLimitBaseline and foreign checkpoint rejection"},
	"httpapi":     {kind: statusPending, reason: "root " + httpapiPendingTag},
	"jev":         {},
	"langfuse":    {kind: statusPending, reason: "root v0.3.0 lacks std/skills"},
	"lispico":     {kind: statusPending, reason: "root v0.2.0 lacks core/flowdef"},
	"mcp":         {},
	"openai":      {kind: statusPending, reason: "root v0.2.0 lacks adapter/internal/sse and types.ParseRetryAfter"},
	"openfeature": {},
	"otel":        {},
	"postgres":    {kind: statusPending, reason: "root v0.2.0 lacks stores.ErrCompactionPayload and stores.ErrCompactionConflict"},
	"redis":       {kind: statusPending, reason: "root v0.3.0 lacks stores.ErrCompactionPayload and stores.ErrCompactionConflict"},
}

// requiredConformance maps a module directory base name to the conformance
// entry points that must be observed passing in the go test -json events.
var requiredConformance = map[string][]string{
	"anthropic": {"TestModelConformance"},
	"adkgo":     {"TestConformance"},
	"docker":    {"TestSandboxConformance"},
	"eino":      {"TestConformance"},
	"openai":    {"TestModelConformance"},
	"otel":      {"TestOTelExporter"},
	"postgres": {
		"TestSessionLog",
		"TestCheckpoints",
		"TestRuns",
		"TestJournal",
		"TestAuditLog",
		"TestEventLog",
		"TestOutputs",
		"TestOutputsForkCascade",
		"TestNotes",
		"TestRedaction",
	},
	"redis": {
		"TestEventLog",
		"TestRedisEventLogScenarios",
		"TestRedisPoolScenarios",
	},
	"httpapi": {"TestHTTPScenarios", "TestHealth"},
	"agui": {
		"TestScenarios",
		"TestScenariosLive",
		"TestScenariosState",
		"TestScenariosTools",
		"TestScenariosTree",
		"TestTransportParity",
		"TestRestartReplay",
	},
	"cel":      {"TestCELScenarios", "TestCapabilities"},
	"jev":      {"TestJevDecider"},
	"langfuse": {"TestLangfuse"},
	"lispico":  {"TestScenarios", "TestCapabilities"},
	"mcp": {
		"TestLoopback",
		"TestLoopbackApproval",
		"TestMRTR",
		"TestTasksServerLifecycle",
		"TestServerStatelessResume",
	},
	"openfeature": {"TestFlagsBridge", "TestFrozenSnapshotStableDuringOutage"},
}

// expectedRoots pins, per adapter module, the published root version its
// go.mod must require. Values mirror the require lines in the modules'
// go.mod files; a pending module pins the version that will unblock it, so
// the pin and the go.mod bump move together with the tag.
var expectedRoots = map[string]string{
	"adkgo":       "v0.2.0",
	"agui":        "v0.3.0",
	"anthropic":   "v0.2.0",
	"cel":         "v0.2.0",
	"docker":      "v0.2.0",
	"e2b":         "v0.2.0",
	"eino":        "v0.2.0",
	"httpapi":     "v0.4.0",
	"jev":         "v0.2.0",
	"langfuse":    "v0.3.0",
	"lispico":     "v0.2.0",
	"mcp":         "v0.3.0",
	"openai":      "v0.2.0",
	"openfeature": "v0.3.0",
	"otel":        "v0.3.0",
	"postgres":    "v0.2.0",
	"redis":       "v0.3.0",
}

// expectedRoot returns the published root version the adapter in dir must
// pin.
func expectedRoot(dir string) string {
	return expectedRoots[filepath.Base(dir)]
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "adapterverify:", err)
		os.Exit(1)
	}
}

type moduleList []string

func (m *moduleList) String() string { return strings.Join(*m, ",") }

func (m *moduleList) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func run(args []string, stdout, stderr io.Writer) error {
	return runIn(".", args, stdout, stderr)
}

// runIn verifies the release inventory rooted at root. The default subject
// set is every adapter module the go.work use block and the adapter/
// directory agree on; -mod narrows it. The default sweep lists pending and
// blocked modules as SKIP and reports the result incomplete without
// failing; an explicit -mod request for one reports UNVERIFIED and fails.
func runIn(root string, args []string, stdout, stderr io.Writer) error {
	var mods moduleList
	set := flag.NewFlagSet("adapterverify", flag.ContinueOnError)
	set.Var(&mods, "mod", "adapter module directory to verify (repeatable; defaults to all adapter modules)")
	deadline := set.Duration("deadline", 20*time.Minute, "aggregate deadline for the whole verification run")
	printList := set.Bool("list", false, "print one inventory line per module (module, status, witnesses) and exit without verifying")
	if err := set.Parse(args); err != nil {
		return err
	}

	statuses := moduleStatuses
	subjects, err := resolveSubjects(root, statuses)
	if err != nil {
		return err
	}
	if err := checkWitnesses(subjects, statuses); err != nil {
		return err
	}
	if named := []string(mods); len(named) > 0 {
		picked := make([]string, 0, len(named))
		for _, dir := range named {
			clean := filepath.Clean(dir)
			if filepath.Dir(clean) != "adapter" {
				return fmt.Errorf("%s is not an adapter module directory of the form adapter/<module>", dir)
			}
			base := filepath.Base(clean)
			if _, ok := statuses[base]; !ok {
				return fmt.Errorf("unknown adapter module %s", dir)
			}
			if !slices.Contains(subjects, base) {
				return fmt.Errorf("module %s has no directory under %s", dir, filepath.Join(root, "adapter"))
			}
			picked = append(picked, base)
		}
		sort.Strings(picked)
		subjects = picked
	}

	width := 0
	for _, base := range subjects {
		if n := len("adapter/" + base); n > width {
			width = n
		}
	}
	if *printList {
		for _, base := range subjects {
			witnesses := "-"
			if w := requiredConformance[base]; len(w) > 0 {
				witnesses = strings.Join(w, ",")
			}
			if _, ferr := fmt.Fprintf(stdout, "%-*s  %s  %s\n", width, "adapter/"+base, statuses[base], witnesses); ferr != nil {
				return ferr
			}
		}
		return nil
	}

	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(*deadline))
	defer cancel()

	explicit := len(mods) > 0
	failed := false
	var unverified []string
	for _, base := range subjects {
		dir := filepath.Join(root, "adapter", base)
		if statuses[base].kind != statusEligible {
			unverified = append(unverified, "adapter/"+base)
			label := "SKIP"
			if explicit {
				label = "UNVERIFIED"
			}
			if _, ferr := fmt.Fprintf(stdout, "%-*s %s (%s)\n", width, "adapter/"+base, label, statuses[base]); ferr != nil {
				return ferr
			}
			continue
		}
		mod, err := verifyModule(ctx, dir, stdout, stderr)
		if err != nil {
			failed = true
			if _, ferr := fmt.Fprintf(stdout, "%-*s FAIL %v\n", width, "adapter/"+base, err); ferr != nil {
				return ferr
			}
			continue
		}
		if _, ferr := fmt.Fprintf(stdout, "%-*s PASS (%s)\n", width, "adapter/"+base, mod); ferr != nil {
			return ferr
		}
	}
	if failed {
		return errors.New("release verification incomplete: one or more adapter modules failed verification")
	}
	if len(unverified) == 0 {
		return nil
	}
	summary := fmt.Sprintf("release verification incomplete: %d unverified module(s): %s", len(unverified), strings.Join(unverified, ", "))
	if explicit {
		return errors.New(summary)
	}
	_, err = fmt.Fprintln(stdout, summary)
	return err
}

// resolveSubjects reconciles the go.work use block with the adapter module
// directories on disk and returns the sorted subject bases; the run refuses
// to start while the two disagree or a module is missing from the inventory.
func resolveSubjects(root string, statuses map[string]moduleStatus) ([]string, error) {
	uses, err := goWorkAdapterUses(root)
	if err != nil {
		return nil, err
	}
	disk, err := diskAdapterModules(root)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(uses, disk) {
		return nil, fmt.Errorf("go.work declares adapter modules %v but adapter/ holds %v; release verification refuses to run while the two disagree", uses, disk)
	}
	for _, base := range disk {
		if _, ok := statuses[base]; !ok {
			return nil, fmt.Errorf("adapter/%s is not in the release inventory; give it an explicit pending or blocked status, or witnesses, in moduleStatuses", base)
		}
	}
	return disk, nil
}

// goWorkAdapterUses parses the go.work use block and returns the sorted
// adapter/* module directory bases it declares; other uses are ignored.
func goWorkAdapterUses(root string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil {
		return nil, fmt.Errorf("read go.work: %w", err)
	}
	var adapters []string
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
				if base, ok := adapterUseBase(u); ok {
					adapters = append(adapters, base)
				}
			}
		case inBlock:
			if base, ok := adapterUseBase(trimmed); ok {
				adapters = append(adapters, base)
			}
		}
	}
	sort.Strings(adapters)
	return adapters, nil
}

// adapterUseBase normalizes one use entry and reports whether it names a
// direct adapter/* module directory.
func adapterUseBase(use string) (string, bool) {
	base, ok := strings.CutPrefix(strings.TrimPrefix(use, "./"), "adapter/")
	if !ok || base == "" || strings.Contains(base, "/") {
		return "", false
	}
	return base, true
}

// diskAdapterModules lists the sorted adapter/* directories that declare a
// module with a go.mod.
func diskAdapterModules(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "adapter"))
	if err != nil {
		return nil, fmt.Errorf("read adapter directory: %w", err)
	}
	var mods []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, "adapter", e.Name(), "go.mod")); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("stat adapter/%s: %w", e.Name(), err)
		}
		mods = append(mods, e.Name())
	}
	sort.Strings(mods)
	return mods, nil
}

// checkWitnesses refuses a release-eligible module that declares no required
// conformance witnesses: a missing requiredConformance entry used to yield
// zero checks silently.
func checkWitnesses(subjects []string, statuses map[string]moduleStatus) error {
	for _, base := range subjects {
		if statuses[base].kind != statusEligible {
			continue
		}
		if len(requiredConformance[base]) == 0 {
			return fmt.Errorf("adapter/%s is release-eligible but requiredConformance declares no witnesses; add the conformance entry points that must pass, or record an explicit pending or blocked status", base)
		}
	}
	return nil
}

// goTestEvent is one event of go test -json output.
type goTestEvent struct {
	Action  string
	Package string
	Test    string
}

func verifyModule(ctx context.Context, dir string, stdout, stderr io.Writer) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("aggregate deadline expired before %s: %w", dir, err)
	}
	copyDir, err := os.MkdirTemp("", "adapterverify-")
	if err != nil {
		return "", fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(copyDir) }()

	mod, err := copyTree(copyDir, dir)
	if err != nil {
		return "", fmt.Errorf("copy module: %w", err)
	}
	goModPath := filepath.Join(copyDir, "go.mod")
	goSumPath := filepath.Join(copyDir, "go.sum")
	if err := rejectReplace(goModPath, dir, mod); err != nil {
		return "", err
	}
	if err := requireRoot(goModPath, dir, mod, expectedRoot(dir)); err != nil {
		return "", err
	}

	srcMod, srcSum, err := readManifests(dir, goModPath, goSumPath)
	if err != nil {
		return "", err
	}

	env := append(os.Environ(), "GOWORK=off")
	argvFor := func(argv []string) []string { return append([]string{"-C", copyDir}, argv...) }
	run := func(label string, argv []string) error {
		cmd := exec.CommandContext(ctx, "go", argvFor(argv)...)
		cmd.Env = env
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("go %s: aggregate release-verification deadline expired: %w", label, ctx.Err())
			}
			return fmt.Errorf("go %s: %w", label, err)
		}
		return nil
	}

	// Dependency contract: tidy cleanliness, download and verify of the
	// declared published dependencies, and module-graph inspection.
	for _, argv := range [][]string{
		{"mod", "tidy", "-diff"},
		{"mod", "download"},
		{"mod", "verify"},
	} {
		if err := run(strings.Join(argv, " "), argv); err != nil {
			return "", err
		}
	}
	if err := inspectModuleGraph(ctx, copyDir, env, dir, mod, expectedRoot(dir), stderr); err != nil {
		return "", err
	}

	if err := run("build -p 2 ./...", []string{"build", "-p", "2", "./..."}); err != nil {
		return "", err
	}

	passed, skipped, err := runConformance(ctx, copyDir, dir, env, stdout, stderr)
	if err != nil {
		return "", err
	}

	if err := compareManifests(dir, goModPath, goSumPath, srcMod, srcSum); err != nil {
		return "", err
	}

	base := filepath.Base(dir)
	for _, entry := range requiredConformance[base] {
		switch {
		case skipped[entry]:
			return "", fmt.Errorf("%s (%s): required conformance entry %s was skipped; release verification requires it to execute and pass", dir, mod, entry)
		case !passed[entry]:
			return "", fmt.Errorf("%s (%s): required conformance entry %s has no passing test event; release verification requires it to execute and pass", dir, mod, entry)
		}
	}
	return mod, nil
}

// readManifests captures the source and copied manifest bytes for the
// before/after comparison.
func readManifests(dir, copyGoMod, copyGoSum string) (srcMod, srcSum []byte, err error) {
	srcMod, err = os.ReadFile(copyGoMod)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: read copied go.mod: %w", dir, err)
	}
	srcSum, err = os.ReadFile(copyGoSum)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("%s: read copied go.sum: %w", dir, err)
	}
	return srcMod, srcSum, nil
}

// compareManifests refuses any change the dependency commands made to the
// isolated copy's go.mod or go.sum.
func compareManifests(dir, copyGoMod, copyGoSum string, srcMod, srcSum []byte) error {
	afterMod, err := os.ReadFile(copyGoMod)
	if err != nil {
		return fmt.Errorf("%s: re-read copied go.mod: %w", dir, err)
	}
	if !bytes.Equal(srcMod, afterMod) {
		return fmt.Errorf("%s: dependency commands modified the copied go.mod; release verification requires byte-identical manifests", dir)
	}
	afterSum, err := os.ReadFile(copyGoSum)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: re-read copied go.sum: %w", dir, err)
	}
	if !bytes.Equal(srcSum, afterSum) {
		return fmt.Errorf("%s: dependency commands modified the copied go.sum; release verification requires byte-identical manifests", dir)
	}
	return nil
}

// runConformance runs the module's tests non-short with JSON events and
// returns the top-level tests observed passing and skipped.
func runConformance(ctx context.Context, copyDir, dir string, env []string, stdout, stderr io.Writer) (map[string]bool, map[string]bool, error) {
	argv := []string{"test", "-json", "-timeout", "10m", "-p", "2", "-parallel", "2"}
	switch filepath.Base(dir) {
	case "postgres", "redis":
		argv = append(argv, "-tags", "full")
	}
	argv = append(argv, "./...")
	var events bytes.Buffer
	cmd := exec.CommandContext(ctx, "go", append([]string{"-C", copyDir}, argv...)...)
	cmd.Env = env
	cmd.Stdout = io.MultiWriter(stdout, &events)
	cmd.Stderr = stderr
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return nil, nil, fmt.Errorf("go test: aggregate release-verification deadline expired: %w", ctx.Err())
	}

	passed := map[string]bool{}
	skipped := map[string]bool{}
	dec := json.NewDecoder(&events)
	for {
		var ev goTestEvent
		if err := dec.Decode(&ev); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, nil, fmt.Errorf("%s: parse go test -json events: %w", dir, err)
		}
		if ev.Test == "" || strings.Contains(ev.Test, "/") {
			continue
		}
		switch ev.Action {
		case "pass":
			passed[ev.Test] = true
		case "skip":
			skipped[ev.Test] = true
		}
	}
	if runErr != nil {
		return nil, nil, fmt.Errorf("go %s: %w", strings.Join(argv, " "), runErr)
	}
	return passed, skipped, nil
}

// listedModule is one object of the go list -m -json all stream.
type listedModule struct {
	Path     string
	Version  string
	Indirect bool
	Replace  *struct {
		Path string
	}
	Error *struct {
		Err string
	}
}

// inspectModuleGraph runs go list -m -json all in the isolated copy and
// refuses replacement metadata, module errors, and any root selection other
// than the direct expected-version requirement.
func inspectModuleGraph(ctx context.Context, copyDir string, env []string, dir, mod, want string, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, "go", "-C", copyDir, "list", "-m", "-json", "all")
	cmd.Env = env
	cmd.Stderr = stderr
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("go list -m: aggregate release-verification deadline expired: %w", ctx.Err())
		}
		return fmt.Errorf("go list -m -json all: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(out))
	sawRoot := false
	for {
		var m listedModule
		if err := dec.Decode(&m); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("%s (%s): parse go list -m -json all: %w", dir, mod, err)
		}
		if m.Replace != nil {
			return fmt.Errorf("%s (%s): module graph selects %s through a replacement; an isolated release verification refuses it", dir, mod, m.Path)
		}
		if m.Error != nil {
			return fmt.Errorf("%s (%s): module graph error for %s: %s", dir, mod, m.Path, m.Error.Err)
		}
		if m.Path == rootModulePath {
			sawRoot = true
			if m.Indirect {
				return fmt.Errorf("%s (%s): %s is an indirect requirement; release verification requires a direct %s requirement", dir, mod, rootModulePath, want)
			}
			if m.Version != want {
				return fmt.Errorf("%s (%s): selected %s version is %s; release verification requires %s", dir, mod, rootModulePath, m.Version, want)
			}
		}
	}
	if !sawRoot {
		return fmt.Errorf("%s (%s): module graph does not select %s; release verification requires a direct %s requirement", dir, mod, rootModulePath, want)
	}
	return nil
}

// requireRoot reads the copied go.mod and refuses anything other than a
// direct github.com/victorzhuk/gohan requirement at the expected published
// version before any command runs, so a wrong requirement is never
// rewritten or fetched.
func requireRoot(path, dir, mod, want string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read go.mod: %w", err)
	}
	inBlock := false
	found := false
	for i, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case inBlock && trimmed == ")":
			inBlock = false
		case strings.HasPrefix(trimmed, "require ") && strings.HasSuffix(trimmed, "("):
			inBlock = true
		case strings.HasPrefix(trimmed, "require "):
			if matches, err := requireLine(strings.TrimPrefix(trimmed, "require "), i, dir, mod, want); err != nil {
				return err
			} else if matches {
				found = true
			}
		case inBlock:
			if matches, err := requireLine(trimmed, i, dir, mod, want); err != nil {
				return err
			} else if matches {
				found = true
			}
		}
	}
	if !found {
		return fmt.Errorf("%s (%s): go.mod has no direct %s %s requirement; release verification requires it", dir, mod, rootModulePath, want)
	}
	return nil
}

// requireLine reports whether the require line names the root module and
// refuses an indirect annotation or a version other than the expected one.
func requireLine(trimmed string, i int, dir, mod, want string) (bool, error) {
	fields := strings.Fields(trimmed)
	if len(fields) < 2 || fields[0] != rootModulePath {
		return false, nil
	}
	for _, f := range fields[2:] {
		if f == "//" {
			break
		}
		if f == "indirect" {
			return false, fmt.Errorf("%s (%s): %s is an indirect requirement at line %d; release verification requires a direct %s requirement", dir, mod, rootModulePath, i+1, want)
		}
	}
	if fields[1] != want {
		return false, fmt.Errorf("%s (%s): go.mod requires %s %s at line %d; release verification requires %s", dir, mod, rootModulePath, fields[1], i+1, want)
	}
	return true, nil
}

// rejectReplace reads the copied go.mod and refuses any replace directive,
// single or in a block, naming the module directory and module path.
func rejectReplace(path, dir, mod string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read go.mod: %w", err)
	}
	inBlock := false
	for i, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "replace") && strings.HasSuffix(trimmed, "("):
			inBlock = true
		case inBlock && trimmed == ")":
			inBlock = false
		case inBlock || strings.HasPrefix(trimmed, "replace"):
			return fmt.Errorf("%s (%s): go.mod declares a replace directive at line %d; an isolated release verification refuses it", dir, mod, i+1)
		}
	}
	return nil
}

// copyTree copies the module directory to dst and returns the module path
// declared in the copied go.mod.
func copyTree(dst, src string) (string, error) {
	mod := ""
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := os.WriteFile(target, data, info.Mode().Perm()); err != nil {
			return err
		}
		if d.Name() == "go.mod" && mod == "" {
			mod = modulePathOf(string(data))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if mod == "" {
		return "", fmt.Errorf("%s: no module directive in go.mod", src)
	}
	return mod, nil
}

func modulePathOf(data string) string {
	for _, line := range strings.Split(data, "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(rest)
		}
	}
	return ""
}
