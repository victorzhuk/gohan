// Command apicheck compares the exported API of a module directory in the
// working tree against the same module at a tag, materialising the tag in a
// temporary local clone, and exits nonzero when an exported symbol was
// removed or changed in a way source compatibility cannot survive. The
// comparison is semantic: it loads both module graphs with go/types export
// data, so identity and inferred types matter, and compares the two graphs
// by named identity rendered per package, never by pointer equality.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "apicheck:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("apicheck", flag.ContinueOnError)
	dir := fs.String("dir", ".", "module directory inside the repository")
	tag := fs.String("tag", "", "baseline tag to diff against (required)")
	dumpPorts := fs.Bool("dump-ports", false, "print one line per exported interface type instead of diffing a tag")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dumpPorts {
		return dumpPortSets(*dir)
	}
	if *tag == "" {
		fs.Usage()
		return errors.New("-tag is required")
	}

	root, err := gitOut(".", "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	modDir, err := relToRoot(root, *dir)
	if err != nil {
		return err
	}

	work, err := os.MkdirTemp("", "apicheck-")
	if err != nil {
		return fmt.Errorf("create temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(work) }()
	wt, err := baselineCheckout(root, *tag, work)
	if err != nil {
		return err
	}

	mod, err := modulePath(filepath.Join(root, modDir))
	if err != nil {
		return err
	}
	base := filepath.Join(wt, modDir)
	head := filepath.Join(root, modDir)
	corrected, fixup, cleanup, err := correctBaseline(root, base, *tag)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}
	baseModMode := modModeReadOnly
	if corrected != "" {
		base = corrected
		baseModMode = modModeMod
	}
	breaks, err := compareTrees(base, baseModMode, head, modModeReadOnly)
	if err != nil {
		return err
	}
	if fixup != nil {
		fmt.Printf("api:check: historical exception verified: %s and %s peel to the same release commit %s\n", fixup.tag, fixup.rootTag, fixup.commit)
		fmt.Printf("api:check: historical correction applied: %s %s -> %s\n", fixup.requireModule, fixup.from, fixup.to)
	}
	breaks = applyExceptions(breaks)
	if len(breaks) == 0 {
		fmt.Printf("api:check: %s: exported API compatible with %s\n", mod, *tag)
		return nil
	}
	return reportBreaks(mod, *tag, breaks)
}

// apiExceptions maps a diff string exactly as diffTrees renders it to the
// reason the change survives source compatibility despite the textual
// difference. A checker-level exception is the last resort: the entry must
// name one symbol and carry a reason a reader can verify. An applied
// exception is always printed, never silent.
var apiExceptions = map[string]string{
	"std/cache: type Outcome: changed from struct{Hit bool;Tokens int} to chains.Outcome": "type alias to a struct of identical shape: every literal, switch and field access compiles unchanged, and a duplicated struct would break the Extra type-assertion across the mark/read seam",
}

// applyExceptions drops the breaks named by apiExceptions, printing each
// applied exception with its reason, and returns the breaks that stay
// incompatible.
func applyExceptions(breaks []breakage) []breakage {
	if len(breaks) == 0 {
		return breaks
	}
	kept := breaks[:0]
	for _, b := range breaks {
		reason, ok := apiExceptions[string(b)]
		if !ok {
			kept = append(kept, b)
			continue
		}
		fmt.Printf("api:check: exception applied: %s\napi:check:           reason: %s\n", b, reason)
	}
	return kept
}

// Pre-v1 modules report incompatible changes without failing: breaking
// changes are allowed before v1 and are recorded in CHANGELOG.md instead of
// gating CI.
func reportBreaks(mod, tag string, breaks []breakage) error {
	if len(breaks) == 0 {
		return nil
	}
	fmt.Printf("api:check: %s: incompatible change(s) against %s:\n", mod, tag)
	for _, b := range breaks {
		fmt.Printf("  %s\n", b)
	}
	if majorOf(tag) == 0 {
		fmt.Printf("api:check: %s: module is pre-v1, reporting incompatible change(s) without failing\n", mod)
		return nil
	}
	return fmt.Errorf("%s: %d incompatible change(s) against %s", mod, len(breaks), tag)
}

// majorOf reads the major version from the tag's last path segment, which is
// the semver part for both root tags (v0.1.0) and adapter tags
// (adapter/otel/v0.1.0). A tag without a semver tail is treated as v1: the
// strict path is the safe default.
func majorOf(tag string) int {
	ver := tag[strings.LastIndex(tag, "/")+1:]
	if !strings.HasPrefix(ver, "v") {
		return 1
	}
	major, _, _ := strings.Cut(ver[1:], ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return 1
	}
	return n
}

func relToRoot(root, dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve %s: %w", dir, err)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil {
		return "", fmt.Errorf("resolve %s against %s: %w", dir, root, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s is outside the repository", dir)
	}
	return rel, nil
}

func modulePath(dir string) (string, error) {
	blob, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("read go.mod in %s: %w", dir, err)
	}
	for _, line := range strings.Split(string(blob), "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.TrimSpace(name), nil
		}
	}
	return "", fmt.Errorf("no module directive in %s/go.mod", dir)
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func baselineCheckout(root, ref, work string) (string, error) {
	sha, err := gitOut(root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(work, "base")
	// A shared local clone reads the original objects and owns its index and refs.
	if _, err := gitOut(work, "clone", "--local", "--shared", "--no-checkout", "--", root, dir); err != nil {
		return "", err
	}
	if _, err := gitOut(dir, "-c", "core.hooksPath=/dev/null", "checkout", "--detach", sha); err != nil {
		return "", err
	}
	return dir, nil
}

// break is one incompatible change, rendered as "importpath: symbol: why".
type breakage string

// symbol is one exported package-level object loaded from export data. A
// struct type keeps its exported field types separately, so additive keyed
// field growth is recognised as compatible while a removal or retype of a
// base field still breaks. identity carries the package-path-qualified
// canonical form of the symbol's own type shape; the field-wise growth
// comparison may only merge symbols whose identity matches, and identity is
// a string, so baseline and candidate graphs compare without pointer
// equality.
type symbol struct {
	render       string
	identity     string
	fields       map[string]string
	isStruct     bool
	methods      map[string]methodShape
	isInterface  bool
	isFunc       bool
	typeName     string
	typeParamsID string
}

// methodShape is one entry of an interface's completed method set: its
// rendered signature and its package-qualified identity. Both compare, so
// neither a textual collision nor a same-shaped type from another package
// passes for an unchanged method.
type methodShape struct {
	render   string
	identity string
}

// modMode constants select the go list module mode. -mod=mod is permitted
// only on a disposable corrected baseline copy that must gain a go.sum
// entry; -mod=readonly keeps every other load from rewriting go.mod/go.sum.
const (
	modModeMod      = "-mod=mod"
	modModeReadOnly = "-mod=readonly"
)

// diffTrees loads both module graphs in separate type-checking sessions and
// reports every exported symbol that was removed or whose type changed.
// Symbols added in head are compatible growth and are not reported.
func diffTrees(baseDir, headDir string) ([]breakage, error) {
	return compareTrees(baseDir, modModeReadOnly, headDir, modModeReadOnly)
}

// compareTrees loads both trees with the go list module modes the caller
// selects and diffs their exported symbols.
func compareTrees(baseDir, baseModMode, headDir, headModMode string) ([]breakage, error) {
	base, err := loadPackages(baseDir, baseModMode)
	if err != nil {
		return nil, fmt.Errorf("load base %s: %w", baseDir, err)
	}
	head, err := loadPackages(headDir, headModMode)
	if err != nil {
		return nil, fmt.Errorf("load head %s: %w", headDir, err)
	}
	var out []breakage
	for _, p := range sortedKeys(base) {
		syms, ok := head[p]
		if !ok {
			for _, name := range sortedKeys(base[p]) {
				out = append(out, breakage(fmt.Sprintf("%s: %s: package removed", p, name)))
			}
			continue
		}
		for _, name := range sortedKeys(base[p]) {
			got, ok := syms[name]
			if !ok {
				if methodSurvivesOnPointer(name, base[p][name], syms) {
					continue
				}
				out = append(out, breakage(fmt.Sprintf("%s: %s: removed", p, name)))
				continue
			}
			if breaking(base[p][name], got) {
				text := fmt.Sprintf("%s: %s: changed from %s to %s", p, name, base[p][name].render, got.render)
				// Identical renders hide an alias retarget: name both
				// canonical identities so the break names the real change.
				// A visible render change already names the difference.
				if base[p][name].render == got.render && base[p][name].identity != got.identity {
					text += fmt.Sprintf(" (identity changed from %s to %s)", base[p][name].identity, got.identity)
				}
				out = append(out, breakage(text))
			}
		}
	}
	return out, nil
}

// methodSurvivesOnPointer reports whether a base method absent from head by
// declaration stays callable on the pointer method set. Moving an unchanged
// method from *T to T preserves the *T method set and adds it to T, which is
// compatible; only the reverse move removes the method from T's method set.
func methodSurvivesOnPointer(name string, base *symbol, head map[string]*symbol) bool {
	i := strings.Index(name, ") ")
	if !strings.HasPrefix(name, "method (*") || i < 0 {
		return false
	}
	typeName := strings.TrimPrefix(name[:i], "method (*")
	valueName := "method (" + typeName + ") " + name[i+2:]
	got, ok := head[valueName]
	return ok && callableIdentity(base.identity) == callableIdentity(got.identity)
}

func callableIdentity(identity string) string {
	if i := strings.Index(identity, " "); i >= 0 {
		return identity[i:]
	}
	return identity
}

// gohanHandles names the package-qualified gohan handles whose completed
// method sets may grow additively across releases: the Conversation handle
// and the generic Flow handle in core.
var gohanHandles = map[string]bool{
	"github.com/victorzhuk/gohan/core.Conversation": true,
	"github.com/victorzhuk/gohan/core.Flow":         true,
}

// handleGrowsCompatibly reports whether the handle's completed method set
// only grew: every base method survives with the same rendered signature
// and identity in head. A removal or any signature change breaks, and an
// imported parameter type change breaks through its identity.
func handleGrowsCompatibly(base, head *symbol) bool {
	if base.typeParamsID != head.typeParamsID {
		return false
	}
	for name, m := range base.methods {
		if head.methods[name] != m {
			return false
		}
	}
	return true
}

// breaking reports whether one symbol change cannot survive source
// compatibility. A change of the canonical named identity always breaks:
// alpha.Coder and beta.Coder are different types however equal their shapes
// are. Two struct types of one identity compare field-wise: every exported
// field present in base must survive with the same type in head; fields
// added in head are keyed-literal-compatible growth. The gohan handles are
// the one carve-out: their completed method sets may grow additively, while
// a removed or changed method still breaks.
func breaking(base, head *symbol) bool {
	if base.isInterface && head.isInterface && base.typeName == head.typeName && gohanHandles[base.typeName] {
		return !handleGrowsCompatibly(base, head)
	}
	if base.identity != head.identity {
		return true
	}
	if base.isStruct && head.isStruct {
		for name, t := range base.fields {
			if head.fields[name] != t {
				return true
			}
		}
		return false
	}
	if base.isFunc && head.isFunc {
		return false
	}
	return base.render != head.render
}

// loadTree type-checks the module tree rooted at dir and maps relative
// import path to the checked package. Walk, parse and type-check errors
// fail the load: an unrelated load error is never tolerated. Module-internal
// imports resolve from the same tree, external imports from export data
// built by `go list -deps -export` against the module's own manifest.
// modMode is the go list module mode passed to exportData.
func loadTree(dir, modMode string) (map[string]*types.Package, error) {
	modPath := ""
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		if p, err := modulePath(dir); err == nil {
			modPath = p
		}
	}
	fset := token.NewFileSet()
	units, err := parseUnits(fset, dir)
	if err != nil {
		return nil, err
	}
	if len(units) == 0 {
		return nil, fmt.Errorf("no Go packages found in %s", dir)
	}
	setUnitPaths(units, modPath)
	var ext types.Importer
	if externalImports(units, modPath) {
		exports, err := exportData(dir, modMode)
		if err != nil {
			return nil, err
		}
		lookup := func(p string) (io.ReadCloser, error) {
			file, ok := exports[p]
			if !ok {
				return nil, fmt.Errorf("no export data for %s", p)
			}
			return os.Open(file)
		}
		ext = importer.ForCompiler(fset, "gc", lookup)
	}
	l := &loader{
		fset:    fset,
		modPath: modPath,
		units:   units,
		ext:     ext,
		done:    map[string]*types.Package{},
		doing:   map[string]bool{},
	}
	pkgs := map[string]*types.Package{}
	for _, key := range sortedKeys(units) {
		pkg, err := l.check(key)
		if err != nil {
			return nil, err
		}
		pkgs[key] = pkg
	}
	return pkgs, nil
}

// loadPackages maps each package of the loaded tree through packageSymbols,
// keeping the relative import path key of loadTree.
func loadPackages(dir, modMode string) (map[string]map[string]*symbol, error) {
	loaded, err := loadTree(dir, modMode)
	if err != nil {
		return nil, err
	}
	pkgs := map[string]map[string]*symbol{}
	for _, key := range sortedKeys(loaded) {
		pkgs[key] = packageSymbols(loaded[key])
	}
	return pkgs, nil
}

// methodSignature renders one explicit method as "Name(params) (results)"
// with package-relative type names; parameter names are not part of the
// surface, and an empty result tuple renders as "()".
func methodSignature(m *types.Func, q types.Qualifier) string {
	sig := m.Type().(*types.Signature)
	var b strings.Builder
	b.WriteString(m.Name())
	b.WriteString(tupleString(sig.Params(), sig.Variadic(), q))
	if sig.Results().Len() == 0 {
		b.WriteString("()")
	} else {
		b.WriteString(" ")
		b.WriteString(tupleString(sig.Results(), false, q))
	}
	return b.String()
}

// dumpPortSets prints one tab-separated line per exported named interface of
// the tree rooted at dir: import path, type name, the sorted explicit method
// names and a fourth column holding each method's signature rendered as
// "Name(params) (results)", joined by ";" and empty when the interface
// declares no method. The generator joins on this output, so it stays a pure
// printer: no exceptions, no comparison, and load errors fail the run rather
// than printing a partial dump. The api:check comparison covers the
// completed method set including embedded interfaces, which is a superset
// of this explicit-method listing.
func dumpPortSets(dir string) error {
	// parseUnits skips dot-prefixed entries, and the walk root itself is
	// named "." when dir is relative, so load "." only in absolute form.
	root, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", dir, err)
	}
	pkgs, err := loadTree(root, modModeReadOnly)
	if err != nil {
		return err
	}
	var lines []string
	for _, key := range sortedKeys(pkgs) {
		pkg := pkgs[key]
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			obj, ok := scope.Lookup(name).(*types.TypeName)
			if !ok || !obj.Exported() || obj.IsAlias() {
				continue
			}
			named, ok := obj.Type().(*types.Named)
			if !ok {
				continue
			}
			it, ok := named.Underlying().(*types.Interface)
			if !ok {
				continue
			}
			type method struct {
				name, sig string
			}
			methods := make([]method, 0, it.NumExplicitMethods())
			for i := range it.NumExplicitMethods() {
				m := it.ExplicitMethod(i)
				if _, ok := m.Type().(*types.Signature); !ok {
					continue
				}
				methods = append(methods, method{m.Name(), methodSignature(m, types.RelativeTo(pkg))})
			}
			sort.Slice(methods, func(i, j int) bool { return methods[i].name < methods[j].name })
			names := make([]string, len(methods))
			sigs := make([]string, len(methods))
			for i, m := range methods {
				names[i], sigs[i] = m.name, m.sig
			}
			lines = append(lines, pkg.Path()+"\t"+name+"\t"+strings.Join(names, ",")+"\t"+strings.Join(sigs, ";"))
		}
	}
	sort.Strings(lines)
	for _, line := range lines {
		_, _ = fmt.Fprintln(os.Stdout, line)
	}
	return nil
}

// unit is one package of the compared tree: its relative key, full import
// path and parsed files.
type unit struct {
	path  string
	files []*ast.File
}

// parseUnits walks the module tree and parses every package file, using the
// same traversal rules as the comparison: testdata, dot- and underscore
// directories and nested modules are skipped, test files are ignored.
func parseUnits(fset *token.FileSet, dir string) (map[string]*unit, error) {
	units := map[string]*unit{}
	err := filepath.WalkDir(dir, func(d string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := e.Name()
		if e.IsDir() {
			if name == "testdata" || strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			if d != dir {
				if _, statErr := os.Stat(filepath.Join(d, "go.mod")); statErr == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		match, err := build.Default.MatchFile(filepath.Dir(d), name)
		if err != nil {
			return fmt.Errorf("match build constraints %s: %w", d, err)
		}
		if !match {
			return nil
		}
		rel, err := filepath.Rel(dir, filepath.Dir(d))
		if err != nil {
			return err
		}
		key := filepath.ToSlash(rel)
		file, err := parser.ParseFile(fset, d, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", d, err)
		}
		u, ok := units[key]
		if !ok {
			u = &unit{}
			units[key] = u
		}
		u.files = append(u.files, file)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return units, nil
}

// setUnitPaths gives every parsed unit its full import path under the module
// before type checking starts. Without it every package of the tree is
// registered with an empty path, so the qualifier collapses cross-package
// types to their bare names and alpha.Coder renders exactly like beta.Coder.
func setUnitPaths(units map[string]*unit, modPath string) {
	if modPath == "" {
		return
	}
	for key, u := range units {
		u.path = path.Join(modPath, key)
	}
}

// externalImports reports whether the tree imports anything outside its own
// module, so export data is only built when it is actually needed.
func externalImports(units map[string]*unit, modPath string) bool {
	if modPath == "" {
		for _, u := range units {
			if len(u.files) > 0 && importsOf(u.files) {
				return true
			}
		}
		return false
	}
	for _, u := range units {
		for _, f := range u.files {
			for _, imp := range f.Imports {
				p, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					continue
				}
				if _, ok := moduleRel(modPath, p); !ok {
					return true
				}
			}
		}
	}
	return false
}

func importsOf(files []*ast.File) bool {
	for _, f := range files {
		if len(f.Imports) > 0 {
			return true
		}
	}
	return false
}

// loader type-checks the parsed units of one tree in one session. A cycle
// yields a fresh placeholder package, and type-check errors are tolerated
// so the declared surface is still extracted.
type loader struct {
	fset    *token.FileSet
	modPath string
	units   map[string]*unit
	ext     types.Importer
	done    map[string]*types.Package
	doing   map[string]bool
}

func (l *loader) check(key string) (*types.Package, error) {
	if p, ok := l.done[key]; ok {
		return p, nil
	}
	u := l.units[key]
	if l.doing[key] {
		return types.NewPackage(u.path, ""), nil
	}
	l.doing[key] = true
	defer delete(l.doing, key)
	conf := &types.Config{Importer: importerFunc(l.importFor)}
	pkg, err := conf.Check(u.path, l.fset, u.files, nil)
	if err != nil {
		return nil, err
	}
	l.done[key] = pkg
	return pkg, nil
}

func (l *loader) importFor(p string) (*types.Package, error) {
	if l.modPath != "" {
		if key, ok := moduleRel(l.modPath, p); ok {
			if _, ok := l.units[key]; ok {
				return l.check(key)
			}
		}
	}
	if l.ext != nil {
		return l.ext.Import(p)
	}
	return nil, fmt.Errorf("unresolved import %s", p)
}

type importerFunc func(string) (*types.Package, error)

func (f importerFunc) Import(p string) (*types.Package, error) { return f(p) }

// exportData builds the module at dir and returns import path to export
// data file for every package in its dependency graph. modMode selects the
// go list module mode: -mod=mod is allowed only for a disposable corrected
// copy that must update go.sum; -mod=readonly protects the live manifest.
func exportData(dir, modMode string) (map[string]string, error) {
	cmd := exec.Command("go", "list", modMode, "-deps", "-export", "-json", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -deps -export in %s: %w: %s", dir, err, strings.TrimSpace(stderr.String()))
	}
	exports := map[string]string{}
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for dec.More() {
		var pkg struct {
			ImportPath string
			Export     string
			Error      *struct{ Err string }
		}
		if err := dec.Decode(&pkg); err != nil {
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		if pkg.Export == "" {
			if pkg.Error != nil {
				return nil, fmt.Errorf("go list: %s: %s", pkg.ImportPath, pkg.Error.Err)
			}
			continue
		}
		exports[pkg.ImportPath] = pkg.Export
	}
	return exports, nil
}

// moduleRel maps an import path to its position inside the module: the
// module root is ".", subpackages keep their slash path, other modules are
// skipped.
func moduleRel(modPath, ip string) (string, bool) {
	if ip == modPath {
		return ".", true
	}
	if rest, ok := strings.CutPrefix(ip, modPath+"/"); ok {
		return rest, true
	}
	return "", false
}

// packageSymbols extracts the exported surface of one package: "func Name",
// "type Name", "const Name", "var Name" and "method (T) M" keys.
func packageSymbols(pkg *types.Package) map[string]*symbol {
	syms := map[string]*symbol{}
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		obj := scope.Lookup(name)
		if !obj.Exported() || obj.Parent() != scope {
			continue
		}
		switch o := obj.(type) {
		case *types.Func:
			sig, ok := o.Type().(*types.Signature)
			if !ok || sig.Recv() != nil {
				continue
			}
			syms["func "+name] = &symbol{
				render:   signatureString(sig, types.RelativeTo(pkg)),
				identity: signatureIdentity(sig, ""),
				isFunc:   true,
			}
		case *types.TypeName:
			t := o.Type()
			var named *types.Named
			if n, ok := t.(*types.Named); ok && !o.IsAlias() {
				named = n
				for m := range named.Methods() {
					if !m.Exported() {
						continue
					}
					sig, ok := m.Type().(*types.Signature)
					if !ok || sig.Recv() == nil {
						continue
					}
					key := "method (" + recvString(sig.Recv().Type(), pkg) + ") " + m.Name()
					recvTP := map[*types.TypeParam]string{}
					buildTypeParamMap(sig.RecvTypeParams(), "r", recvTP)
					syms[key] = &symbol{
						render:   signatureString(sig, types.RelativeTo(pkg)),
						identity: signatureIdentity(sig, canonicalTypeWith(sig.Recv().Type(), recvTP)),
						isFunc:   true,
					}
				}
				t = named.Underlying()
			}
			syms["type "+name] = shapeSymbol(t, types.RelativeTo(pkg), o, named)
		case *types.Const:
			syms["const "+name] = &symbol{render: types.TypeString(o.Type(), types.RelativeTo(pkg)), identity: canonicalType(o.Type())}
		case *types.Var:
			syms["var "+name] = &symbol{render: types.TypeString(o.Type(), types.RelativeTo(pkg)), identity: canonicalType(o.Type())}
		}
	}
	return syms
}

// shapeSymbol renders the comparison shape of a type: structs and interfaces
// expand their members, aliases and other shapes render as the type itself,
// so an imported type identity change cannot pass as a textual match. The
// symbol carries the canonical identity of the shape: a named type declares
// its own package-path-qualified name, so a change of the imported type a
// symbol refers to breaks even when the two shapes are field-for-field
// equal.
func shapeSymbol(shape types.Type, q types.Qualifier, self *types.TypeName, named *types.Named) *symbol {
	tpMap := map[*types.TypeParam]string{}
	tpID := ""
	if named != nil && named.TypeParams().Len() > 0 {
		buildTypeParamMap(named.TypeParams(), "", tpMap)
		tpID = typeParamsIdentity(named.TypeParams(), tpMap)
	}
	identity := canonicalTypeWith(shape, tpMap)
	typeName := ""
	if self != nil && !self.IsAlias() {
		typeName = canonicalName(self)
		identity = typeName + tpID
	}
	switch t := shape.(type) {
	case *types.Struct:
		render, fields := structShape(t, tpMap)
		return &symbol{render: render, identity: identity, fields: fields, isStruct: true, typeParamsID: tpID}
	case *types.Interface:
		render, id, methods := interfaceShape(t, q, tpMap)
		return &symbol{render: render, identity: identity + id, methods: methods, isInterface: true, typeName: typeName, typeParamsID: tpID}
	default:
		return &symbol{render: types.TypeString(shape, q), identity: identity, typeParamsID: tpID}
	}
}

func buildTypeParamMap(list *types.TypeParamList, prefix string, out map[*types.TypeParam]string) {
	if list == nil {
		return
	}
	for i := range list.Len() {
		out[list.At(i)] = fmt.Sprintf("$%s%d", prefix, i)
	}
}

func typeParamsIdentity(list *types.TypeParamList, tpMap map[*types.TypeParam]string) string {
	if list == nil || list.Len() == 0 {
		return ""
	}
	parts := make([]string, 0, list.Len())
	for i := range list.Len() {
		parts = append(parts, canonicalTypeWith(list.At(i).Constraint(), tpMap))
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func typeParamsString(list *types.TypeParamList, q types.Qualifier) string {
	if list == nil || list.Len() == 0 {
		return ""
	}
	parts := make([]string, 0, list.Len())
	for i := range list.Len() {
		tp := list.At(i)
		parts = append(parts, tp.Obj().Name()+" "+types.TypeString(tp.Constraint(), q))
	}
	return strings.Join(parts, ", ")
}

// canonicalType uses package paths because baseline and candidate types
// come from separate type-checker graphs.
func canonicalType(t types.Type) string {
	return canonicalTypeWith(t, nil)
}

func canonicalTypeWith(t types.Type, tpMap map[*types.TypeParam]string) string {
	switch u := t.(type) {
	case *types.TypeParam:
		if id, ok := tpMap[u]; ok {
			return id
		}
		return fmt.Sprintf("$%d", u.Index())
	case *types.Named:
		name := canonicalName(u.Obj())
		if name == "" {
			name = u.Obj().Name()
		}
		args := u.TypeArgs()
		if args.Len() == 0 {
			return name
		}
		parts := make([]string, 0, args.Len())
		for i := range args.Len() {
			parts = append(parts, canonicalTypeWith(args.At(i), tpMap))
		}
		return name + "[" + strings.Join(parts, ",") + "]"
	case *types.Alias:
		return canonicalTypeWith(types.Unalias(u), tpMap)
	case *types.Basic:
		return types.TypeString(types.Typ[u.Kind()], nil)
	case *types.Pointer:
		return "*" + canonicalTypeWith(u.Elem(), tpMap)
	case *types.Slice:
		return "[]" + canonicalTypeWith(u.Elem(), tpMap)
	case *types.Array:
		return fmt.Sprintf("[%d]%s", u.Len(), canonicalTypeWith(u.Elem(), tpMap))
	case *types.Map:
		return "map[" + canonicalTypeWith(u.Key(), tpMap) + "]" + canonicalTypeWith(u.Elem(), tpMap)
	case *types.Chan:
		dir := "chan "
		switch u.Dir() {
		case types.SendOnly:
			dir = "chan<- "
		case types.RecvOnly:
			dir = "<-chan "
		}
		return dir + canonicalTypeWith(u.Elem(), tpMap)
	case *types.Union:
		terms := make([]string, 0, u.Len())
		for i := range u.Len() {
			term := u.Term(i)
			s := canonicalTypeWith(term.Type(), tpMap)
			if term.Tilde() {
				s = "~" + s
			}
			terms = append(terms, s)
		}
		sort.Strings(terms)
		return strings.Join(terms, "|")
	case *types.Interface:
		if u.Empty() {
			return "any"
		}
		parts := make([]string, 0, u.NumExplicitMethods()+u.NumEmbeddeds())
		for i := range u.NumExplicitMethods() {
			m := u.ExplicitMethod(i)
			if sig, ok := m.Type().(*types.Signature); ok {
				parts = append(parts, m.Name()+" "+signatureIdentityWith(sig, "", tpMap))
			}
		}
		for i := range u.NumEmbeddeds() {
			parts = append(parts, canonicalTypeWith(u.EmbeddedType(i), tpMap))
		}
		sort.Strings(parts)
		return "interface{" + strings.Join(parts, ";") + "}"
	case *types.Signature:
		return "func" + signatureIdentityWith(u, "", tpMap)
	}
	return types.TypeString(t, nil)
}

// canonicalName renders the package-path-qualified name of a named type or
// alias; builtin and uninstantiated scope objects have no package and
// contribute the empty string, which equals trivially across graphs.
func canonicalName(obj *types.TypeName) string {
	pkg := obj.Pkg()
	if pkg == nil || pkg.Path() == "" {
		return ""
	}
	return pkg.Path() + "." + obj.Name()
}

// signatureIdentity renders the canonical parameter and result sequence of a
// signature, prefixed by the canonical receiver.
func signatureIdentity(sig *types.Signature, recv string) string {
	return signatureIdentityWith(sig, recv, nil)
}

func signatureIdentityWith(sig *types.Signature, recv string, outerTP map[*types.TypeParam]string) string {
	tpMap := make(map[*types.TypeParam]string, len(outerTP)+sig.RecvTypeParams().Len()+sig.TypeParams().Len())
	for k, v := range outerTP {
		tpMap[k] = v
	}
	recvTP := ""
	if sig.RecvTypeParams().Len() > 0 {
		buildTypeParamMap(sig.RecvTypeParams(), "r", tpMap)
		recvTP = typeParamsIdentity(sig.RecvTypeParams(), tpMap)
	}
	funcTP := ""
	if sig.TypeParams().Len() > 0 {
		buildTypeParamMap(sig.TypeParams(), "", tpMap)
		funcTP = typeParamsIdentity(sig.TypeParams(), tpMap)
	}
	if recv == "" && recvTP == "" && funcTP == "" && sig.Params().Len() == 0 && sig.Results().Len() == 0 {
		return ""
	}
	return recv + recvTP + " " + funcTP + "(" + tupleIdentity(sig.Params(), sig.Variadic(), tpMap) + ")(" + tupleIdentity(sig.Results(), false, tpMap) + ")"
}

func tupleIdentity(t *types.Tuple, variadic bool, tpMap map[*types.TypeParam]string) string {
	parts := make([]string, 0, t.Len())
	for i := range t.Len() {
		typ := t.At(i).Type()
		if variadic && i == t.Len()-1 {
			if sl, ok := typ.(*types.Slice); ok {
				parts = append(parts, "..."+canonicalTypeWith(sl.Elem(), tpMap))
				continue
			}
		}
		parts = append(parts, canonicalTypeWith(typ, tpMap))
	}
	return strings.Join(parts, ",")
}

// signatureString renders a signature as "func(params)(results)" with
// package-relative type names; parameter names are not part of the surface.
func signatureString(sig *types.Signature, q types.Qualifier) string {
	var b strings.Builder
	b.WriteString("func")
	if sig.TypeParams().Len() > 0 {
		b.WriteString("[" + typeParamsString(sig.TypeParams(), q) + "]")
	}
	b.WriteString(tupleString(sig.Params(), sig.Variadic(), q))
	b.WriteString(tupleString(sig.Results(), false, q))
	return b.String()
}

func tupleString(t *types.Tuple, variadic bool, q types.Qualifier) string {
	parts := make([]string, 0, t.Len())
	for i := range t.Len() {
		typ := t.At(i).Type()
		if variadic && i == t.Len()-1 {
			if sl, ok := typ.(*types.Slice); ok {
				parts = append(parts, "..."+types.TypeString(sl.Elem(), q))
				continue
			}
		}
		parts = append(parts, types.TypeString(typ, q))
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// recvString renders a method receiver. A receiver of a generic type carries
// its type parameters ("*Box[T]"), which no instantiation ever produces, so
// generic methods compare against their generic declaration.
func recvString(t types.Type, pkg *types.Package) string {
	ptr := false
	if p, ok := t.(*types.Pointer); ok {
		ptr = true
		t = p.Elem()
	}
	s := types.TypeString(t, types.RelativeTo(pkg))
	if named, ok := t.(*types.Named); ok && named.TypeArgs().Len() == 0 && named.TypeParams().Len() > 0 {
		s = named.Obj().Name() + "[" + tparamNames(named.TypeParams()) + "]"
	}
	if ptr {
		s = "*" + s
	}
	return s
}

func tparamNames(list *types.TypeParamList) string {
	names := make([]string, 0, list.Len())
	for i := range list.Len() {
		names = append(names, list.At(i).Obj().Name())
	}
	return strings.Join(names, ",")
}

// structShape renders an exported-field shape sorted by field text and
// returns the per-field canonical type map used for the compatible-growth
// comparison.
func structShape(st *types.Struct, tpMap map[*types.TypeParam]string) (string, map[string]string) {
	parts := make([]string, 0, st.NumFields())
	fields := make(map[string]string, st.NumFields())
	for i := range st.NumFields() {
		f := st.Field(i)
		rendered := types.TypeString(f.Type(), nil)
		canonical := canonicalTypeWith(f.Type(), tpMap)
		if f.Embedded() {
			fields[rendered] = canonical
		} else {
			if !f.Exported() {
				continue
			}
			fields[f.Name()] = canonical
			rendered = f.Name() + " " + rendered
		}
		parts = append(parts, rendered)
	}
	sort.Strings(parts)
	return "struct{" + strings.Join(parts, ";") + "}", fields
}

func interfaceShape(it *types.Interface, q types.Qualifier, tpMap map[*types.TypeParam]string) (string, string, map[string]methodShape) {
	parts := make([]string, 0, it.NumMethods())
	ids := make([]string, 0, it.NumMethods())
	methods := make(map[string]methodShape, it.NumMethods())
	for i := range it.NumMethods() {
		m := it.Method(i)
		sig, ok := m.Type().(*types.Signature)
		if !ok {
			continue
		}
		render := signatureString(sig, q)
		identity := signatureIdentityWith(sig, "", tpMap)
		parts = append(parts, m.Name()+" "+render)
		ids = append(ids, m.Name()+" "+identity)
		methods[m.Name()] = methodShape{render: render, identity: identity}
	}
	sort.Strings(parts)
	sort.Strings(ids)
	return "interface{" + strings.Join(parts, ";") + "}", strings.Join(ids, ";"), methods
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// The historical baseline exception is bound to one published pair: the
// adapter/otel/v0.1.0 tag whose module is github.com/victorzhuk/gohan/adapter/otel
// and the root v0.1.0 release commit of github.com/victorzhuk/gohan. No
// other tag, module path or requirement receives a correction.
const (
	historicalAdapterTag    = "adapter/otel/v0.1.0"
	historicalAdapterModule = "github.com/victorzhuk/gohan/adapter/otel"
	historicalRootModule    = "github.com/victorzhuk/gohan"
	historicalRootTag       = "v0.1.0"
)

// baselineFixup records one verified historical baseline correction: the
// only manifest edit the comparison may ever apply, and always in a
// temporary copy of the baseline module.
type baselineFixup struct {
	requireModule string
	from, to      string
	tag, rootTag  string
	commit        string
}

// correctBaseline detects the published historical pattern in the baseline
// manifest: a root requirement pinned v0.0.0 plus the workspace replacement
// `replace M => ../..`. The exception applies only to the published pair —
// tag adapter/otel/v0.1.0, baseline module
// github.com/victorzhuk/gohan/adapter/otel, required root module
// github.com/victorzhuk/gohan with root tag v0.1.0 — and when the two tags
// peel to the same release commit, it copies the baseline module to
// a temporary directory, corrects only that requirement to the root tag
// version and drops exactly that replacement. Every other situation leaves
// the baseline untouched; a peeled-commit mismatch is refused outright.
func correctBaseline(root, base, tag string) (string, *baselineFixup, func(), error) {
	blob, err := os.ReadFile(filepath.Join(base, "go.mod"))
	if err != nil {
		return "", nil, nil, fmt.Errorf("read baseline go.mod: %w", err)
	}
	var replaceLeft string
	for _, line := range strings.Split(string(blob), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 4 && fields[0] == "replace" && fields[2] == "=>" && fields[3] == "../.." {
			if replaceLeft != "" && replaceLeft != fields[1] {
				return "", nil, nil, errors.New("baseline declares more than one workspace replacement: refusing baseline correction")
			}
			replaceLeft = fields[1]
		}
	}
	if replaceLeft == "" {
		return "", nil, nil, nil
	}
	var from string
	for _, line := range strings.Split(string(blob), "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 2 && fields[0] == replaceLeft && strings.HasPrefix(fields[1], "v") {
			if fields[1] != "v0.0.0" {
				return "", nil, nil, nil
			}
			from = fields[1]
		}
	}
	if from == "" {
		return "", nil, nil, nil
	}
	if tag != historicalAdapterTag || replaceLeft != historicalRootModule {
		return "", nil, nil, fmt.Errorf("baseline requires %s %s with a workspace replacement but tag %s is outside the published historical exception %s: refusing baseline correction", replaceLeft, from, tag, historicalAdapterTag)
	}
	mod, err := modulePath(base)
	if err != nil {
		return "", nil, nil, err
	}
	if mod != historicalAdapterModule {
		return "", nil, nil, fmt.Errorf("baseline module %s is outside the published historical exception %s: refusing baseline correction", mod, historicalAdapterModule)
	}
	rootTag := path.Base(tag)
	if rootTag != historicalRootTag {
		return "", nil, nil, fmt.Errorf("baseline requires %s %s with a workspace replacement but tag %s names no published root release %s: refusing baseline correction", replaceLeft, from, tag, historicalRootTag)
	}
	commit, err := gitOut(root, "rev-parse", tag+"^{commit}")
	if err != nil {
		return "", nil, nil, err
	}
	rootCommit, err := gitOut(root, "rev-parse", rootTag+"^{commit}")
	if err != nil {
		return "", nil, nil, err
	}
	if commit != rootCommit {
		return "", nil, nil, fmt.Errorf("%s and %s peel to different commits (%s, %s): refusing baseline correction", tag, rootTag, commit, rootCommit)
	}
	dir, err := os.MkdirTemp("", "apicheck-corrected-")
	if err != nil {
		return "", nil, nil, fmt.Errorf("create corrected baseline dir: %w", err)
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := copyTree(base, dir); err != nil {
		cleanup()
		return "", nil, nil, fmt.Errorf("copy baseline %s: %w", base, err)
	}
	if err := rewriteManifest(filepath.Join(dir, "go.mod"), replaceLeft, from, rootTag); err != nil {
		cleanup()
		return "", nil, nil, err
	}
	fixup := &baselineFixup{
		requireModule: replaceLeft,
		from:          from,
		to:            rootTag,
		tag:           tag,
		rootTag:       rootTag,
		commit:        commit,
	}
	return dir, fixup, cleanup, nil
}

// rewriteManifest applies the one permitted correction in the copied go.mod:
// the defective root requirement moves to the corrected version and exactly
// that workspace replacement is dropped.
func rewriteManifest(file, module, from, to string) error {
	blob, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("read copied go.mod: %w", err)
	}
	lines := strings.Split(string(blob), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) >= 4 && fields[0] == "replace" && fields[1] == module && fields[3] == "../.." {
			continue
		}
		if len(fields) >= 2 && fields[0] == module && fields[1] == from {
			line = strings.Replace(line, from, to, 1)
		}
		out = append(out, line)
	}
	if err := os.WriteFile(file, []byte(strings.Join(out, "\n")), 0o644); err != nil {
		return fmt.Errorf("write corrected go.mod: %w", err)
	}
	return nil
}

// copyTree duplicates a module directory file by file into dst.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, e os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if e.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, body, 0o644)
	})
}
