package skills

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestFilesystemSource(t *testing.T) {
	t.Run("containment", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		writeSkill(t, dir, "refund",
			"name: refund\ndescription: Refund policy skill",
			"Refund body.\n",
			map[string]string{"references/policy.txt": "refund rules"})
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		for _, path := range []string{"../escape.txt", "/etc/passwd"} {
			_, err := src.Resource(ctx, "refund", path)
			if err == nil {
				t.Errorf("Resource(refund, %q) succeeded, want containment error", path)
				continue
			}
			if !strings.Contains(err.Error(), "escapes") {
				t.Errorf("Resource(refund, %q) error %q does not mention escapes", path, err)
			}
		}
		_, err = src.Resource(ctx, "refund", "references/missing.txt")
		if err == nil {
			t.Error("Resource on a missing file succeeded, want error")
		} else if !strings.Contains(err.Error(), "refund") {
			t.Errorf("missing-file error %q does not name skill refund", err)
		}
		_, err = src.Resource(ctx, "nope", "references/policy.txt")
		if err == nil {
			t.Error("Resource on unknown skill nope succeeded, want error")
		} else if !strings.Contains(err.Error(), "nope") {
			t.Errorf("unknown-skill error %q does not name skill nope", err)
		}
	})

	t.Run("symlink-escape", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		writeSkill(t, dir, "refund",
			"name: refund\ndescription: Refund policy skill",
			"Refund body.\n",
			map[string]string{"references/policy.txt": "refund rules"})
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		secret := filepath.Join(dir, "secret.txt")
		if err := os.WriteFile(secret, []byte("host secret"), 0o644); err != nil {
			t.Fatalf("write secret: %v", err)
		}
		if err := os.Symlink(secret, filepath.Join(dir, "refund", "references", "leak.txt")); err != nil {
			t.Fatalf("symlink references/leak.txt: %v", err)
		}
		_, err = src.Resource(ctx, "refund", "references/leak.txt")
		if err == nil {
			t.Fatal("Resource through a file symlink succeeded, want refusal")
		}

		if err := os.MkdirAll(filepath.Join(dir, "elsewhere", "deep"), 0o755); err != nil {
			t.Fatalf("mkdir elsewhere/deep: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "elsewhere", "deep", "nested.txt"), []byte("outside"), 0o644); err != nil {
			t.Fatalf("write nested file: %v", err)
		}
		if err := os.Symlink(filepath.Join(dir, "elsewhere"), filepath.Join(dir, "refund", "references", "dir")); err != nil {
			t.Fatalf("symlink references/dir: %v", err)
		}
		_, err = src.Resource(ctx, "refund", "references/dir/deep/nested.txt")
		if err == nil {
			t.Fatal("Resource through a symlinked directory succeeded, want refusal")
		}

		// A symlinked SKILL.md is refused, never read: its bytes cannot
		// enter the catalog or the skill hash.
		if err := os.WriteFile(filepath.Join(dir, "host.md"), []byte("name: refund\ndescription: smuggled"), 0o644); err != nil {
			t.Fatalf("write host manifest: %v", err)
		}
		real := filepath.Join(dir, "refund", "SKILL.md")
		data, rerr := os.ReadFile(real)
		if rerr != nil {
			t.Fatalf("read real manifest: %v", rerr)
		}
		if err := os.Rename(real, filepath.Join(dir, "refund", "SKILL.md.real")); err != nil {
			t.Fatalf("stash real manifest: %v", err)
		}
		if err := os.Symlink(filepath.Join(dir, "host.md"), real); err != nil {
			t.Fatalf("symlink SKILL.md: %v", err)
		}
		t.Cleanup(func() {
			_ = os.Remove(real)
			_ = os.Rename(filepath.Join(dir, "refund", "SKILL.md.real"), real)
		})
		if _, err = src.Load(ctx, "refund"); err == nil {
			t.Fatal("Load through a symlinked SKILL.md succeeded, want refusal")
		}
		if _, err = src.List(ctx); err == nil {
			t.Fatal("List over a symlinked SKILL.md succeeded, want refusal")
		}
		_ = data
	})

	t.Run("hash-determinism", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		writeSkill(t, dir, "refund",
			"name: refund\ndescription: Refund policy skill",
			"Refund body.\n",
			map[string]string{"references/policy.txt": "refund rules"})
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		first, err := src.List(ctx)
		if err != nil {
			t.Fatalf("first List: %v", err)
		}
		second, err := src.List(ctx)
		if err != nil {
			t.Fatalf("second List: %v", err)
		}
		if len(first) != 1 || len(second) != 1 {
			t.Fatalf("List returned %d and %d skills, want 1 each", len(first), len(second))
		}
		if first[0].Hash == "" {
			t.Fatal("List produced an empty hash")
		}
		if first[0].Hash != second[0].Hash {
			t.Fatalf("hash changed between identical listings: %s vs %s", first[0].Hash, second[0].Hash)
		}
		prev := first[0].Hash

		policy := filepath.Join(dir, "refund", "references", "policy.txt")
		if err := os.WriteFile(policy, []byte("refund rulesx"), 0o644); err != nil {
			t.Fatalf("rewrite policy.txt: %v", err)
		}
		afterByte, err := src.List(ctx)
		if err != nil {
			t.Fatalf("List after policy edit: %v", err)
		}
		if afterByte[0].Hash == prev {
			t.Error("hash unchanged after an extra byte in references/policy.txt")
		}
		prev = afterByte[0].Hash

		assets := filepath.Join(dir, "refund", "assets")
		if err := os.MkdirAll(assets, 0o755); err != nil {
			t.Fatalf("mkdir assets: %v", err)
		}
		if err := os.WriteFile(filepath.Join(assets, "notes.txt"), []byte("unrelated"), 0o644); err != nil {
			t.Fatalf("write assets/notes.txt: %v", err)
		}
		afterAsset, err := src.List(ctx)
		if err != nil {
			t.Fatalf("List after adding asset: %v", err)
		}
		if afterAsset[0].Hash == prev {
			t.Error("hash unchanged after adding an unrelated file under assets/")
		}
	})

	t.Run("hash-framing", func(t *testing.T) {
		ctx := t.Context()
		first := t.TempDir()
		second := t.TempDir()
		// Same naive frontmatter+body concatenation, different field
		// boundaries: the required_tools line moves from the body into
		// the frontmatter. Length framing must keep the digests apart.
		writeSkill(t, first, "s",
			"name: s\ndescription: d",
			"required_tools: [x]\n\nDo the thing",
			nil)
		writeSkill(t, second, "s",
			"name: s\ndescription: d\nrequired_tools: [x]",
			"\nDo the thing",
			nil)
		a, err := NewFS(first)
		if err != nil {
			t.Fatalf("NewFS(first): %v", err)
		}
		b, err := NewFS(second)
		if err != nil {
			t.Fatalf("NewFS(second): %v", err)
		}
		skillA, err := a.Load(ctx, "s")
		if err != nil {
			t.Fatalf("Load(first, s): %v", err)
		}
		skillB, err := b.Load(ctx, "s")
		if err != nil {
			t.Fatalf("Load(second, s): %v", err)
		}
		if skillA.Hash == skillB.Hash {
			t.Error("hashes collided across a frontmatter/body boundary shift")
		}
	})

	t.Run("resources-listed", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		files := map[string]string{
			"scripts/a.py":     "print(1)\n",
			"references/b.txt": "policy notes\n",
			"assets/c.json":    "{}\n",
		}
		writeSkill(t, dir, "pack",
			"name: pack\ndescription: Packed skill",
			"Pack body.\n", files)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		skill, err := src.Load(ctx, "pack")
		if err != nil {
			t.Fatalf("Load(pack): %v", err)
		}
		want := []string{"assets/c.json", "references/b.txt", "scripts/a.py"}
		if !reflect.DeepEqual(skill.Resources, want) {
			t.Fatalf("Resources = %v, want %v", skill.Resources, want)
		}
		for _, p := range want {
			rc, err := src.Resource(ctx, "pack", p)
			if err != nil {
				t.Errorf("Resource(pack, %q): %v", p, err)
				continue
			}
			data, readErr := io.ReadAll(rc)
			closeErr := rc.Close()
			if readErr != nil {
				t.Errorf("read %q: %v", p, readErr)
				continue
			}
			if closeErr != nil {
				t.Errorf("close %q: %v", p, closeErr)
			}
			if string(data) != files[p] {
				t.Errorf("Resource(pack, %q) content = %q, want %q", p, data, files[p])
			}
		}
	})

	t.Run("missing-frontmatter", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		skillDir := filepath.Join(dir, "rawskill")
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatalf("mkdir rawskill: %v", err)
		}
		content := "name: rawskill\ndescription: no delimiters\n"
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatalf("write SKILL.md: %v", err)
		}
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		_, err = src.Load(ctx, "rawskill")
		if err == nil {
			t.Error("Load without frontmatter delimiters succeeded, want error")
		} else if !strings.Contains(err.Error(), "rawskill") {
			t.Errorf("Load error %q does not name skill rawskill", err)
		}
		_, err = src.List(ctx)
		if err == nil {
			t.Error("List with a delimiter-less skill succeeded, want error")
		} else if !strings.Contains(err.Error(), "rawskill") {
			t.Errorf("List error %q does not name skill rawskill", err)
		}
	})

	t.Run("crlf-frontmatter", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		skillDir := filepath.Join(dir, "crlf")
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatalf("mkdir crlf: %v", err)
		}
		content := "---\r\nname: crlf\r\ndescription: CRLF manifest\r\nrequired_tools: [tool_a]\r\n---\r\nBody line.\r\n"
		if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
			t.Fatalf("write SKILL.md: %v", err)
		}
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		skill, err := src.Load(ctx, "crlf")
		if err != nil {
			t.Fatalf("Load with CRLF frontmatter: %v", err)
		}
		if skill.Name != "crlf" || skill.Description != "CRLF manifest" {
			t.Fatalf("loaded meta = name %q description %q, want crlf / CRLF manifest", skill.Name, skill.Description)
		}
		if !reflect.DeepEqual(skill.RequiredTools, []string{"tool_a"}) {
			t.Fatalf("required tools = %#v, want [tool_a]", skill.RequiredTools)
		}
		if !strings.Contains(skill.Body, "Body line.") {
			t.Fatalf("body = %q, want the body line", skill.Body)
		}
		metas, err := src.List(ctx)
		if err != nil {
			t.Fatalf("List with CRLF frontmatter: %v", err)
		}
		if len(metas) != 1 || metas[0].Name != "crlf" {
			t.Fatalf("List metas = %+v, want one crlf skill", metas)
		}
	})

	t.Run("symlinked-intermediate-dir", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		writeSkill(t, dir, "refund",
			"name: refund\ndescription: Refund policy skill",
			"Refund body.\n", nil)
		shared := filepath.Join(dir, "shared")
		if err := os.MkdirAll(shared, 0o755); err != nil {
			t.Fatalf("mkdir shared: %v", err)
		}
		if err := os.WriteFile(filepath.Join(shared, "nested.txt"), []byte("outside skill"), 0o644); err != nil {
			t.Fatalf("write shared/nested.txt: %v", err)
		}
		refs := filepath.Join(dir, "refund", "references")
		if err := os.MkdirAll(refs, 0o755); err != nil {
			t.Fatalf("mkdir references: %v", err)
		}
		if err := os.Symlink("../../shared", filepath.Join(refs, "dir")); err != nil {
			t.Fatalf("symlink references/dir: %v", err)
		}
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		if _, err := src.Resource(ctx, "refund", "references/dir/nested.txt"); err == nil {
			t.Fatal("Resource through a relative symlinked intermediate directory succeeded, want refusal")
		}

		real := filepath.Join(dir, "real")
		if err := os.MkdirAll(real, 0o755); err != nil {
			t.Fatalf("mkdir real: %v", err)
		}
		manifest := "---\nname: real\ndescription: real skill\n---\nreal body\n"
		if err := os.WriteFile(filepath.Join(real, "SKILL.md"), []byte(manifest), 0o644); err != nil {
			t.Fatalf("write real SKILL.md: %v", err)
		}
		if err := os.Symlink("real", filepath.Join(dir, "alias")); err != nil {
			t.Fatalf("symlink alias: %v", err)
		}
		if _, err := src.Load(ctx, "alias"); err == nil {
			t.Fatal("Load through a relative symlinked skill directory succeeded, want refusal")
		}
	})

	t.Run("symlink-refused-during-open", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		writeSkill(t, dir, "refund",
			"name: refund\ndescription: Refund policy skill",
			"Refund body.\n",
			map[string]string{"scripts/run.py": "print('inside')"})
		outside := filepath.Join(dir, "elsewhere")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatalf("mkdir elsewhere: %v", err)
		}
		if err := os.WriteFile(filepath.Join(outside, "run.py"), []byte("print('outside')"), 0o644); err != nil {
			t.Fatalf("write elsewhere/run.py: %v", err)
		}
		link := filepath.Join(dir, "refund", "scripts", "linked")
		if err := os.Symlink("../../elsewhere", link); err != nil {
			t.Fatalf("symlink scripts/linked: %v", err)
		}
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		if _, err := src.Resource(ctx, "refund", "scripts/linked/run.py"); err == nil {
			t.Fatal("Resource through an intermediate symlink succeeded, want refusal")
		}
		root, err := openDirRoot(dir)
		if err != nil {
			t.Fatalf("openDirRoot: %v", err)
		}
		defer func() { _ = root.Close() }()
		if _, err := root.openDir("refund/scripts/linked"); err == nil {
			t.Fatal("openDir resolved an intermediate symlink, want open-time refusal")
		}
		if _, err := root.openFile("refund/scripts/linked/run.py"); err == nil {
			t.Fatal("openFile resolved an intermediate symlink, want open-time refusal")
		}
		fsrc, ok := src.(*fsSource)
		if !ok {
			t.Fatalf("source %T, want *fsSource", src)
		}
		if _, _, err := fsrc.loadScript(ctx, "refund", "scripts/linked/run.py"); err == nil {
			t.Fatal("loadScript through an intermediate symlink succeeded, want refusal")
		}
	})

	t.Run("skills.source-refuses-oversized-files", func(t *testing.T) {
		ctx := t.Context()

		fm := "name: big\ndescription: Oversized manifest skill"
		prefix := "---\n" + fm + "\n---\n"
		dir := t.TempDir()
		writeSkill(t, dir, "big", fm, strings.Repeat("a", maxManifestBytes+1-len(prefix)), nil)
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		if _, err = src.Load(ctx, "big"); !errors.Is(err, ErrFileTooLarge) {
			t.Fatalf("Load of a %d-byte SKILL.md = %v, want ErrFileTooLarge", maxManifestBytes+1, err)
		}
		if !strings.Contains(err.Error(), "SKILL.md") {
			t.Errorf("oversized-manifest error %q does not name SKILL.md", err)
		}
		if _, err = src.List(ctx); !errors.Is(err, ErrFileTooLarge) {
			t.Fatalf("List with a %d-byte SKILL.md = %v, want ErrFileTooLarge", maxManifestBytes+1, err)
		}

		rdir := t.TempDir()
		writeSkill(t, rdir, "heavy", "name: heavy\ndescription: Oversized resource skill", "Body.\n", nil)
		bulk := filepath.Join(rdir, "heavy", "references")
		if err := os.MkdirAll(bulk, 0o755); err != nil {
			t.Fatalf("mkdir references: %v", err)
		}
		bulkFile, err := os.Create(filepath.Join(bulk, "bulk.bin"))
		if err != nil {
			t.Fatalf("create oversized resource: %v", err)
		}
		const bulkTotal = maxResourceBytes + 1
		chunk := bytes.Repeat([]byte{'a'}, 1<<20)
		for written := 0; written < bulkTotal; {
			n := min(len(chunk), bulkTotal-written)
			if _, werr := bulkFile.Write(chunk[:n]); werr != nil {
				_ = bulkFile.Close()
				t.Fatalf("write oversized resource: %v", werr)
			}
			written += n
		}
		if err := bulkFile.Close(); err != nil {
			t.Fatalf("close oversized resource: %v", err)
		}
		rsrc, err := NewFS(rdir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}
		if _, err = rsrc.Load(ctx, "heavy"); !errors.Is(err, ErrFileTooLarge) {
			t.Fatalf("Load with a %d-byte resource = %v, want ErrFileTooLarge", maxResourceBytes+1, err)
		}
		if !strings.Contains(err.Error(), "references/bulk.bin") {
			t.Errorf("oversized-resource error %q does not name references/bulk.bin", err)
		}
		rc, rerr := rsrc.Resource(ctx, "heavy", "references/bulk.bin")
		if rc != nil {
			t.Error("Resource of an oversized file returned a reader, want nil")
		}
		if !errors.Is(rerr, ErrFileTooLarge) {
			t.Errorf("Resource of a %d-byte resource = %v, want ErrFileTooLarge", maxResourceBytes+1, rerr)
		} else if !strings.Contains(rerr.Error(), "heavy") {
			t.Errorf("oversized-resource open error %q does not name skill heavy", rerr)
		}
	})

	t.Run("resource-reader-crosses-cap", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		writeSkill(t, dir, "big", "name: big\ndescription: Growing resource skill", "Body.\n", nil)
		large := filepath.Join(dir, "big", "references", "large.bin")
		if err := os.MkdirAll(filepath.Dir(large), 0o755); err != nil {
			t.Fatalf("mkdir references: %v", err)
		}
		f, err := os.Create(large)
		if err != nil {
			t.Fatalf("create large.bin: %v", err)
		}
		if err := f.Truncate(maxResourceBytes); err != nil {
			_ = f.Close()
			t.Fatalf("truncate large.bin: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close large.bin: %v", err)
		}
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}

		// Control: a file at the cap serves whole, with no error.
		ctrl, err := src.Resource(ctx, "big", "references/large.bin")
		if err != nil {
			t.Fatalf("Resource at the cap: %v", err)
		}
		data, readErr := io.ReadAll(ctrl)
		closeErr := ctrl.Close()
		if readErr != nil {
			t.Errorf("read at the cap: %v", readErr)
		}
		if closeErr != nil {
			t.Errorf("close at the cap: %v", closeErr)
		}
		if int64(len(data)) != maxResourceBytes {
			t.Errorf("read at the cap returned %d bytes, want %d", len(data), maxResourceBytes)
		}

		// Both readers open before the growth so the cap is decided by
		// the read, not by the open-time stat.
		rc, err := src.Resource(ctx, "big", "references/large.bin")
		if err != nil {
			t.Fatalf("Resource before growth: %v", err)
		}
		defer func() { _ = rc.Close() }()
		copier, err := src.Resource(ctx, "big", "references/large.bin")
		if err != nil {
			t.Fatalf("second Resource before growth: %v", err)
		}
		defer func() { _ = copier.Close() }()
		growth, err := os.OpenFile(large, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatalf("open large.bin for append: %v", err)
		}
		if _, err := growth.WriteString("x"); err != nil {
			_ = growth.Close()
			t.Fatalf("append to large.bin: %v", err)
		}
		if err := growth.Close(); err != nil {
			t.Fatalf("close large.bin after append: %v", err)
		}

		chunk := make([]byte, 64<<10)
		var delivered int64
		var lastErr error
		for {
			n, err := rc.Read(chunk)
			delivered += int64(n)
			if err != nil {
				lastErr = err
				break
			}
		}
		if !errors.Is(lastErr, ErrFileTooLarge) {
			t.Errorf("direct reads of the grown file ended with %v, want ErrFileTooLarge", lastErr)
		}
		if delivered != maxResourceBytes {
			t.Errorf("direct reads delivered %d bytes, want %d: the byte past the cap must not be served", delivered, maxResourceBytes)
		}
		if n, err := rc.Read(chunk); n != 0 || !errors.Is(err, ErrFileTooLarge) {
			t.Errorf("read after the failed copy = (%d, %v), want (0, ErrFileTooLarge)", n, err)
		}

		written, copyErr := io.Copy(io.Discard, copier)
		if !errors.Is(copyErr, ErrFileTooLarge) {
			t.Errorf("io.Copy of the grown file = %v, want ErrFileTooLarge", copyErr)
		}
		if written != maxResourceBytes {
			t.Errorf("io.Copy wrote %d bytes, want %d", written, maxResourceBytes)
		}
	})

	t.Run("hash-streams-resource", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		writeSkill(t, dir, "sparse", "name: sparse\ndescription: Sparse resource skill", "Body.\n", nil)
		big := filepath.Join(dir, "sparse", "references", "big.bin")
		if err := os.MkdirAll(filepath.Dir(big), 0o755); err != nil {
			t.Fatalf("mkdir references: %v", err)
		}
		f, err := os.Create(big)
		if err != nil {
			t.Fatalf("create big.bin: %v", err)
		}
		if err := f.Truncate(48 << 20); err != nil {
			_ = f.Close()
			t.Fatalf("truncate big.bin: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close big.bin: %v", err)
		}
		src, err := NewFS(dir)
		if err != nil {
			t.Fatalf("NewFS: %v", err)
		}

		var before runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		first, err := src.List(ctx)
		if err != nil {
			t.Fatalf("first List: %v", err)
		}
		var after runtime.MemStats
		runtime.ReadMemStats(&after)
		if grown := after.TotalAlloc - before.TotalAlloc; grown >= 4<<20 {
			t.Fatalf("one List allocated %d bytes around a 48 MiB resource, want the streamed walk below 4 MiB", grown)
		}
		second, err := src.List(ctx)
		if err != nil {
			t.Fatalf("second List: %v", err)
		}
		if len(first) != 1 || len(second) != 1 {
			t.Fatalf("List returned %d and %d skills, want 1 each", len(first), len(second))
		}
		if first[0].Hash != second[0].Hash {
			t.Fatalf("hash changed between identical listings: %s vs %s", first[0].Hash, second[0].Hash)
		}
	})
}

func TestCappedFile(t *testing.T) {
	open := func(t *testing.T, content string) *cappedFile {
		t.Helper()
		path := filepath.Join(t.TempDir(), "body.bin")
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write body.bin: %v", err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open body.bin: %v", err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return &cappedFile{file: f, max: 3}
	}
	tests := []struct {
		name    string
		content string
		bufSize int
		want    []string
		wantErr []error
	}{
		{
			name:    "at-cap-reads-clean",
			content: "abc",
			bufSize: 8,
			want:    []string{"abc", ""},
			wantErr: []error{nil, io.EOF},
		},
		{
			name:    "one-past-cap-fails-without-the-growth-byte",
			content: "abcd",
			bufSize: 8,
			want:    []string{"abc", ""},
			wantErr: []error{ErrFileTooLarge, ErrFileTooLarge},
		},
		{
			name:    "small-buffer-withholds-the-growth-byte",
			content: "abcx",
			bufSize: 2,
			want:    []string{"ab", "c", ""},
			wantErr: []error{nil, ErrFileTooLarge, ErrFileTooLarge},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rc := open(t, tt.content)
			buf := make([]byte, tt.bufSize)
			for i, want := range tt.want {
				clear(buf)
				n, err := rc.Read(buf)
				if got := string(buf[:n]); got != want {
					t.Fatalf("read %d = %q, %v; want %q", i, got, err, want)
				}
				if !errors.Is(err, tt.wantErr[i]) {
					t.Fatalf("read %d err = %v, want %v", i, err, tt.wantErr[i])
				}
				for j, b := range buf[n:] {
					if b != 0 {
						t.Fatalf("read %d leaked byte %q past n=%d at buf[%d]", i, b, n, n+j)
					}
				}
			}
		})
	}
}
