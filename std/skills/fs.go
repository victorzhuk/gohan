package skills

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/internal/yamlmini"
)

// NewFS serves skills from a directory of skill subdirectories, each
// holding one SKILL.md manifest. The directory is checked once so a bad
// deployment fails at wiring time instead of at the first run.
func NewFS(dir string) (SkillSource, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("skills: source dir %q: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("skills: source dir %q is not a directory", dir)
	}
	return &fsSource{dir: dir, trust: types.Trusted}, nil
}

// fsSource reads skills from <dir>/<name>/SKILL.md. Trust is stamped on
// every meta it returns: the zero value of types.Trust is Trusted, so an
// explicit assignment is what keeps the configured level honest.
type fsSource struct {
	dir   string
	trust types.Trust
}

var errFrontmatterDelimiter = errors.New("missing frontmatter delimiter")

// errSkillDirOutside names a skill argument resolving outside the
// source directory; no caller reaches files that way.
var errSkillDirOutside = errors.New("skill directory is outside the source dir")

// skillFile is one parsed SKILL.md: catalog meta, body and resources.
type skillFile struct {
	meta      SkillMeta
	body      string
	resources []string
}

// List enumerates every skill subdirectory carrying a SKILL.md. One
// broken skill fails the whole listing so a damaged tree never shrinks
// the catalog silently.
func (f *fsSource) List(_ context.Context) ([]SkillMeta, error) {
	entries, err := os.ReadDir(f.dir)
	if err != nil {
		return nil, fmt.Errorf("skills: source dir %q: %w", f.dir, err)
	}
	metas := make([]SkillMeta, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(filepath.Join(f.dir, e.Name(), "SKILL.md")); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, fmt.Errorf("skill %q: %w", e.Name(), err)
		}
		file, err := f.read(e.Name())
		if err != nil {
			return nil, err
		}
		metas = append(metas, file.meta)
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].Name < metas[j].Name })
	return metas, nil
}

// Load re-parses one skill from disk. Skills are content, not handles:
// every load reads the current bytes so a pinned hash tracks the tree.
func (f *fsSource) Load(_ context.Context, name string) (Skill, error) {
	file, err := f.read(name)
	if err != nil {
		return Skill{}, err
	}
	return Skill{SkillMeta: file.meta, Body: file.body, Resources: file.resources}, nil
}

// Resource opens one contained skill file under the skill's scripts/,
// references/ or assets/ tree. The prefix check, a skill-directory
// containment check and a filepath.Rel check all stand before the open;
// the target is then resolved on the filesystem and re-contained against
// the resolved skill directory, so a symlink cannot serve host bytes
// the resource walk never hashed.
func (f *fsSource) Resource(_ context.Context, name, path string) (io.ReadCloser, error) {
	if resourceEscapes(path) || !underResourceRoot(path) {
		return nil, fmt.Errorf("skill resource path %q escapes the skill directory", path)
	}
	skillDir := filepath.Join(f.dir, name)
	if relEscapes(f.dir, skillDir) {
		return nil, fmt.Errorf("skill %q: %w", name, errSkillDirOutside)
	}
	target := filepath.Join(skillDir, filepath.FromSlash(path))
	if relEscapes(skillDir, target) {
		return nil, fmt.Errorf("skill resource path %q escapes the skill directory", path)
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, fmt.Errorf("skill %q: %w", name, err)
	}
	root, err := filepath.EvalSymlinks(skillDir)
	if err != nil {
		return nil, fmt.Errorf("skill %q: %w", name, err)
	}
	if relEscapes(root, resolved) {
		return nil, fmt.Errorf("skill resource path %q escapes the skill directory", path)
	}
	info, err := os.Lstat(resolved)
	if err != nil {
		return nil, fmt.Errorf("skill %q: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("skill %q: resource %q is not a regular file", name, path)
	}
	return os.Open(resolved)
}

// underResourceRoot restricts a resource path to the three roots the
// skill layout exposes.
func underResourceRoot(path string) bool {
	switch strings.Split(filepath.ToSlash(path), "/")[0] {
	case "scripts", "references", "assets":
		return true
	}
	return false
}

// relEscapes reports whether target resolves outside base: no filepath.Rel
// answer that climbs out with a ".." prefix may pass.
func relEscapes(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return true
	}
	return filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// read parses <dir>/<name>/SKILL.md into meta, body and resources.
func (f *fsSource) read(name string) (skillFile, error) {
	skillDir := filepath.Join(f.dir, name)
	data, err := os.ReadFile(filepath.Join(skillDir, "SKILL.md"))
	if err != nil {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, err)
	}
	raw, body, err := splitFrontmatter(data)
	if err != nil {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, err)
	}
	entries, err := yamlmini.Parse([]byte(raw))
	if err != nil {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, err)
	}
	meta, err := parseSkillFrontmatter(name, entries)
	if err != nil {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, err)
	}
	resources, lines, err := scanResources(skillDir)
	if err != nil {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, err)
	}
	sum := sha256.Sum256(framedHash(raw, body, lines))
	meta.Trust = f.trust
	meta.Hash = hex.EncodeToString(sum[:])
	return skillFile{meta: meta, body: body, resources: resources}, nil
}

// framedHash digests the skill identity with length framing: raw
// frontmatter, body, a framed line count, then each resource hash line
// carry an 8-byte big-endian length prefix, so a boundary shift between
// fields cannot make two different skills collide.
func framedHash(raw, body string, lines []string) []byte {
	framed := make([]byte, 0, len(raw)+len(body)+8*(len(lines)+3))
	framed = appendFramed(framed, raw)
	framed = appendFramed(framed, body)
	var count [8]byte
	binary.BigEndian.PutUint64(count[:], uint64(len(lines)))
	framed = appendFramed(framed, string(count[:]))
	for _, line := range lines {
		framed = appendFramed(framed, line)
	}
	return framed
}

// appendFramed appends one field behind its 8-byte big-endian length.
func appendFramed(dst []byte, field string) []byte {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(len(field)))
	dst = append(dst, n[:]...)
	return append(dst, field...)
}

// splitFrontmatter separates the exact bytes between the delimiters
// from the body. The body is everything after the closing delimiter
// with one leading newline removed. Delimiter lines tolerate trailing
// whitespace; anything else missing is not a frontmatter document.
func splitFrontmatter(data []byte) (raw, body string, err error) {
	lines := strings.Split(string(data), "\n")
	if strings.TrimRight(lines[0], " \t") != "---" {
		return "", "", errFrontmatterDelimiter
	}
	closing := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == "---" {
			closing = i
			break
		}
	}
	if closing < 0 {
		return "", "", errFrontmatterDelimiter
	}
	return strings.Join(lines[1:closing], "\n"), strings.Join(lines[closing+1:], "\n"), nil
}

// parseSkillFrontmatter validates the restricted grammar against the
// directory name and builds the catalog entry. Every rejection names
// the offending input: nothing reaches the catalog half-parsed.
func parseSkillFrontmatter(dirName string, entries []yamlmini.Entry) (SkillMeta, error) {
	var (
		meta SkillMeta
		desc string
		seen = make(map[string]struct{}, len(entries))
	)
	for _, e := range entries {
		if _, dup := seen[e.Key]; dup {
			return SkillMeta{}, fmt.Errorf("duplicate frontmatter key %q", e.Key)
		}
		seen[e.Key] = struct{}{}
		switch e.Key {
		case "name", "description":
			if e.IsList || e.Value == "" {
				return SkillMeta{}, fmt.Errorf("frontmatter key %q must be a non-empty scalar", e.Key)
			}
			if e.Key == "name" {
				meta.Name = e.Value
			} else {
				desc = e.Value
			}
		case "required_tools":
			if !e.IsList {
				return SkillMeta{}, fmt.Errorf("frontmatter key %q must be a list", e.Key)
			}
			for _, tool := range e.List {
				if tool == "" {
					return SkillMeta{}, fmt.Errorf("frontmatter key %q has an empty entry", e.Key)
				}
				if looksTypedScalar(tool) {
					return SkillMeta{}, fmt.Errorf("frontmatter key %q has a non-string entry %q", "required_tools", tool)
				}
			}
			meta.RequiredTools = append([]string(nil), e.List...)
		default:
			return SkillMeta{}, fmt.Errorf("unknown frontmatter key %q", e.Key)
		}
	}
	if meta.Name == "" {
		return SkillMeta{}, fmt.Errorf("missing required frontmatter key %q", "name")
	}
	if desc == "" {
		return SkillMeta{}, fmt.Errorf("missing required frontmatter key %q", "description")
	}
	if meta.Name != dirName {
		return SkillMeta{}, fmt.Errorf("frontmatter name %q does not match directory %q", meta.Name, dirName)
	}
	meta.Description = desc
	return meta, nil
}

// typedNumber matches the integer and float shapes YAML would read back
// as numbers. The restricted subset has no scalar typing, so a match
// marks a non-string scalar rather than text.
var typedNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?(?:[eE][+-]?[0-9]+)?|\.[0-9]+)$`)

// looksTypedScalar reports whether a frontmatter list entry would be
// typed as anything but a string: number, boolean, null or a bare flow
// indicator.
func looksTypedScalar(s string) bool {
	if typedNumber.MatchString(s) {
		return true
	}
	switch s {
	case "true", "True", "TRUE", "false", "False", "FALSE",
		"null", "Null", "NULL", "~", "{", "}", "[", "]":
		return true
	}
	return false
}

// scanResources collects the sorted resource paths of a skill and the
// hash lines their contents contribute to the skill hash. A missing
// root is absent, not an error.
func scanResources(skillDir string) ([]string, []string, error) {
	var found []resourceHash
	for _, root := range []string{"scripts", "references", "assets"} {
		base := filepath.Join(skillDir, root)
		info, err := os.Stat(base)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !info.IsDir() {
			continue
		}
		if err := collectResources(skillDir, base, &found); err != nil {
			return nil, nil, err
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].rel < found[j].rel })
	paths := make([]string, 0, len(found))
	lines := make([]string, 0, len(found))
	for _, rf := range found {
		paths = append(paths, rf.rel)
		lines = append(lines, rf.rel+":"+rf.sum)
	}
	return paths, lines, nil
}

type resourceHash struct {
	rel string
	sum string
}

// collectResources walks one resource root depth-first, keeping plain
// files only so links never enter the hash or the served set.
func collectResources(skillDir, dir string, out *[]resourceHash) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(dir, e.Name())
		if e.IsDir() {
			if err := collectResources(skillDir, p, out); err != nil {
				return err
			}
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(skillDir, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		*out = append(*out, resourceHash{rel: filepath.ToSlash(rel), sum: hex.EncodeToString(sum[:])})
	}
	return nil
}
