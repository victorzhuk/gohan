package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBenchFlexibleFormats(t *testing.T) {
	out := strings.Join([]string{
		"BenchmarkSingleProc 1000 12.5 ns/op 48 B/op 2 allocs/op",
		"BenchmarkWithProcs-8 2000 9.0 ns/op 100.5 MB/s 3.2 custom/op 64 B/op 1 allocs/op",
		"BenchmarkReordered-4 500 3 allocs/op 128 B/op 40.0 ns/op",
	}, "\n")
	res, err := parseBench(out)
	if err != nil {
		t.Fatalf("parseBench: %v", err)
	}
	if len(res["BenchmarkSingleProc"]) != 1 || res["BenchmarkSingleProc"][0].ns != 12.5 || res["BenchmarkSingleProc"][0].bytes != 48 || res["BenchmarkSingleProc"][0].allocs != 2 {
		t.Fatalf("BenchmarkSingleProc = %+v", res["BenchmarkSingleProc"])
	}
	if len(res["BenchmarkWithProcs"]) != 1 || res["BenchmarkWithProcs"][0].ns != 9.0 || res["BenchmarkWithProcs"][0].bytes != 64 || res["BenchmarkWithProcs"][0].allocs != 1 {
		t.Fatalf("BenchmarkWithProcs = %+v", res["BenchmarkWithProcs"])
	}
	if len(res["BenchmarkReordered"]) != 1 || res["BenchmarkReordered"][0].ns != 40.0 || res["BenchmarkReordered"][0].bytes != 128 || res["BenchmarkReordered"][0].allocs != 3 {
		t.Fatalf("BenchmarkReordered = %+v", res["BenchmarkReordered"])
	}
	if _, err := parseBench("BenchmarkNoMem 100 10.0 ns/op\n"); err == nil {
		t.Fatal("missing B/op and allocs/op accepted")
	}
}

func TestBuildIdentityStableAcrossRunnerName(t *testing.T) {
	saved := detectCPUModel
	t.Cleanup(func() { detectCPUModel = saved })
	detectCPUModel = func() string { return "Test CPU" }
	t.Setenv("ImageOS", "ubuntu24")
	t.Setenv("RUNNER_NAME", "ephemeral-runner-1")
	id1 := buildIdentity("aaa", "bbb", ".", "10x", "1m", 5.0, true, "sha")
	t.Setenv("RUNNER_NAME", "ephemeral-runner-2")
	id2 := buildIdentity("aaa", "bbb", ".", "10x", "1m", 5.0, true, "sha")
	if id1 != id2 || cacheName(id1) != cacheName(id2) {
		t.Fatalf("RUNNER_NAME changed identity: %+v vs %+v", id1, id2)
	}
	detectCPUModel = func() string { return "Other CPU" }
	id3 := buildIdentity("aaa", "bbb", ".", "10x", "1m", 5.0, true, "sha")
	if cacheName(id1) == cacheName(id3) {
		t.Fatalf("CPU change did not affect identity: %+v vs %+v", id1, id3)
	}
}

func TestWorktreeCleanerRemovesOnlyOwnWorktrees(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	existing := filepath.Join(tmp, "existing-wt")
	work := filepath.Join(tmp, "gate-work")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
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
	gitExec(repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "f.txt"), []byte("1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitExec(repo, "add", "f.txt")
	gitExec(repo, "commit", "-qm", "init")
	sha := gitExec(repo, "rev-parse", "HEAD")
	gitExec(repo, "worktree", "add", "--detach", existing, sha)
	before := gitExec(repo, "worktree", "list", "--porcelain")

	cleaner := newWorktreeCleaner(repo, work)
	wt1, err := cleaner.add("base", sha)
	if err != nil {
		t.Fatal(err)
	}
	wt2, err := cleaner.add("head", sha)
	if err != nil {
		t.Fatal(err)
	}
	cleaner.cleanup()
	cleaner.cleanup()

	if _, err := os.Stat(wt1); !os.IsNotExist(err) {
		t.Fatalf("base worktree still exists: %v", err)
	}
	if _, err := os.Stat(wt2); !os.IsNotExist(err) {
		t.Fatalf("head worktree still exists: %v", err)
	}
	if _, err := os.Stat(existing); err != nil {
		t.Fatalf("pre-existing worktree removed: %v", err)
	}
	if after := gitExec(repo, "worktree", "list", "--porcelain"); after != before {
		t.Fatalf("worktree list changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
}
