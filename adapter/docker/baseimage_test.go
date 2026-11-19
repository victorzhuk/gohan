package docker

import (
	"os"
	"path/filepath"
	"testing"
)

// apkCacheDir resolves the host APK cache the base-image provisioning
// mounts into the network-less builder. It fails the test naming the
// fetch script when the cache has not been provisioned on this machine.
func apkCacheDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(repoRoot(t), "adapter", "docker", ".apk-cache")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("docker: apk cache missing at %s: run sh adapter/docker/scripts/fetch-apk-cache.sh", dir)
	}
	return dir
}

// repoRoot walks up from the working directory to the workspace root.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("docker: resolve working directory: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.work")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("docker: no go.work above %s", dir)
		}
		dir = parent
	}
}
