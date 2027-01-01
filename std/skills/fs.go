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
	"syscall"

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

const (
	// maxManifestBytes caps one SKILL.md read; maxResourceBytes caps one
	// hashed or served resource read, so no operator-deployed file can
	// force an unbounded read into the catalog, the hash or the served set.
	maxManifestBytes = 1 << 20
	maxResourceBytes = 64 << 20
)

// ErrFileTooLarge reports a skill file above its read cap.
var ErrFileTooLarge = errors.New("gohan: skill file exceeds the size limit")

// readBounded reads one byte past max so a file of exactly max bytes is
// told apart from a larger one, and refuses the larger one.
func readBounded(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, ErrFileTooLarge
	}
	return data, nil
}

// hashBounded digests r under max bytes without buffering it: one buffer
// serves the whole walk, and a file above max fails like readBounded.
func hashBounded(r io.Reader, max int64, buf []byte) ([]byte, error) {
	h := sha256.New()
	n, err := io.CopyBuffer(h, io.LimitReader(r, max+1), buf)
	if err != nil {
		return nil, err
	}
	if n > max {
		return nil, ErrFileTooLarge
	}
	return h.Sum(nil), nil
}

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
// references/ or assets/ tree. The whole skill tree is reached through an
// os.Root on the source dir, so no path component may resolve outside it,
// and the O_NOFOLLOW open refuses a symlinked final component outright: a
// link is refused, never read. Serving is capped like hashing, per the
// skills spec.
func (f *fsSource) Resource(_ context.Context, name, path string) (io.ReadCloser, error) {
	if resourceEscapes(path) || !underResourceRoot(path) {
		return nil, fmt.Errorf("skill resource path %q escapes the skill directory", path)
	}
	if !filepath.IsLocal(name) {
		return nil, fmt.Errorf("skill %q: %w", name, errSkillDirOutside)
	}
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return nil, fmt.Errorf("skills: source dir %q: %w", f.dir, err)
	}
	defer func() { _ = root.Close() }()
	rel := filepath.Join(name, filepath.FromSlash(path))
	if err := refuseSymlinkElements(root, rel); err != nil {
		return nil, fmt.Errorf("skill %q: %w", name, err)
	}
	file, err := openCapped(root, rel, maxResourceBytes)
	if err != nil {
		return nil, fmt.Errorf("skill %q: %w", name, err)
	}
	return file, nil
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

// refuseSymlinkElements rejects any path component that is a symbolic
// link, including intermediate directories that os.Root would otherwise
// follow inside the source root.
func refuseSymlinkElements(root *os.Root, rel string) error {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/")
	for i := range parts {
		current := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(filepath.FromSlash(current))
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%q is a symbolic link", current)
		}
	}
	return nil
}

// openRegular opens one regular file inside root. os.Root containment
// refuses any component that resolves outside; O_NOFOLLOW refuses a
// symlinked final component, so a link never serves bytes into the
// catalog, the hash or the served set.
func openRegular(root *os.Root, rel string) (*os.File, error) {
	file, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, fmt.Errorf("%q is a symbolic link", rel)
		}
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, fmt.Errorf("%q is not a regular file", rel)
	}
	return file, nil
}

// openCapped opens one regular file for serving and refuses it at once
// when its size already exceeds max, so an oversized file costs a stat,
// never a read.
func openCapped(root *os.Root, rel string, max int64) (*cappedFile, error) {
	file, err := openRegular(root, rel)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if info.Size() > max {
		_ = file.Close()
		return nil, ErrFileTooLarge
	}
	return &cappedFile{file: file, max: max}, nil
}

// cappedFile serves an opened file under max bytes. It reads one byte
// past the cap only to prove the file grew after open: the probe lands
// in a private buffer, so no byte beyond the cap ever reaches the
// caller's slice, and the refusal is sticky.
type cappedFile struct {
	file     *os.File
	max      int64
	consumed int64
	probe    [1]byte
}

// Read refuses once the file crosses max, so the caller never receives
// more than max bytes of a file that grew after open; the read stays
// refused afterwards.
func (c *cappedFile) Read(p []byte) (int, error) {
	if c.consumed > c.max {
		return 0, ErrFileTooLarge
	}
	if len(p) == 0 {
		return 0, nil
	}
	room := c.max - c.consumed
	if int64(len(p)) > room {
		p = p[:room]
	}
	n, err := c.file.Read(p)
	c.consumed += int64(n)
	if err != nil || int64(n) < room {
		return n, err
	}
	// The permitted bytes are served exactly. One private byte decides
	// between growth and EOF: a byte refuses the read and stays refused;
	// an EOF reports now only when this read had no permitted byte, else
	// it rides the caller's next read.
	m, perr := c.file.Read(c.probe[:])
	c.consumed += int64(m)
	if m > 0 {
		return n, ErrFileTooLarge
	}
	if errors.Is(perr, io.EOF) {
		if n == 0 {
			return 0, io.EOF
		}
		return n, nil
	}
	return n, perr
}

// Close releases the capped file's handle.
func (c *cappedFile) Close() error {
	return c.file.Close()
}

// read parses <dir>/<name>/SKILL.md into meta, body and resources. The
// manifest and every resource are read through an os.Root on the source
// dir, so symlinked files are refused instead of serving host bytes into
// the catalog or the skill hash.
func (f *fsSource) read(name string) (skillFile, error) {
	if !filepath.IsLocal(name) {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, errSkillDirOutside)
	}
	root, err := os.OpenRoot(f.dir)
	if err != nil {
		return skillFile{}, fmt.Errorf("skills: source dir %q: %w", f.dir, err)
	}
	defer func() { _ = root.Close() }()
	manifestRel := filepath.Join(name, "SKILL.md")
	if err := refuseSymlinkElements(root, manifestRel); err != nil {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, err)
	}
	manifest, err := openRegular(root, manifestRel)
	if err != nil {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, err)
	}
	data, err := readBounded(manifest, maxManifestBytes)
	cerr := manifest.Close()
	if err != nil {
		return skillFile{}, fmt.Errorf("skill %q: SKILL.md: %w", name, err)
	}
	if cerr != nil {
		return skillFile{}, fmt.Errorf("skill %q: %w", name, cerr)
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
	resources, lines, err := scanResources(root, name)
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
	if strings.TrimRight(lines[0], " \t\r") != "---" {
		return "", "", errFrontmatterDelimiter
	}
	closing := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t\r") == "---" {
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
// root is absent, not an error. The walk stays inside the os.Root, so a
// symlinked resource directory cannot lead the hash outside the source
// dir.
func scanResources(root *os.Root, name string) ([]string, []string, error) {
	var found []resourceHash
	buf := make([]byte, 32<<10)
	for _, sub := range []string{"scripts", "references", "assets"} {
		err := collectResources(root, name, sub, &found, buf)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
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
func collectResources(root *os.Root, name, rel string, out *[]resourceHash, buf []byte) error {
	dirPath := filepath.Join(name, rel)
	if err := refuseSymlinkElements(root, dirPath); err != nil {
		return err
	}
	dir, err := root.Open(dirPath)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := filepath.Join(rel, e.Name())
		if e.IsDir() {
			if err := collectResources(root, name, child, out, buf); err != nil {
				return err
			}
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		filePath := filepath.Join(name, child)
		if err := refuseSymlinkElements(root, filePath); err != nil {
			return err
		}
		file, err := openRegular(root, filePath)
		if err != nil {
			return err
		}
		sum, rerr := hashBounded(file, maxResourceBytes, buf)
		cerr := file.Close()
		if rerr != nil {
			return fmt.Errorf("%s: %w", filepath.ToSlash(child), rerr)
		}
		if cerr != nil {
			return cerr
		}
		*out = append(*out, resourceHash{rel: filepath.ToSlash(child), sum: hex.EncodeToString(sum)})
	}
	return nil
}
