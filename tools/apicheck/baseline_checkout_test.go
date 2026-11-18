package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBaselineCheckoutUsesPrivateGitMetadata(t *testing.T) {
	root := t.TempDir()
	git := func(args ...string) string { return gitFixture(t, root, args...) }
	git("init", "-q")
	file := filepath.Join(root, "snapshot.txt")
	if err := os.WriteFile(file, []byte("baseline"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "--", "snapshot.txt")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "chore(fixture): baseline release")
	git("tag", "baseline")
	if err := os.WriteFile(file, []byte("dirty"), 0600); err != nil {
		t.Fatal(err)
	}
	before := git("worktree", "list", "--porcelain")
	base, err := baselineCheckout(root, "baseline", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if s, err := os.ReadFile(filepath.Join(base, "snapshot.txt")); err != nil || string(s) != "baseline" {
		t.Fatalf("baseline contents %q, err %v", s, err)
	}
	if st, err := os.Stat(filepath.Join(base, ".git")); err != nil || !st.IsDir() {
		t.Fatal("baseline has no private Git directory")
	}
	if s, err := os.ReadFile(file); err != nil || string(s) != "dirty" || git("worktree", "list", "--porcelain") != before {
		t.Fatal("baseline checkout changed the source tree")
	}
}
