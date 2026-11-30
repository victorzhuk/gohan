package skills

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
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
	})
}
