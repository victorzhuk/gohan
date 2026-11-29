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
	dir, err := filepath.Abs(".apk-cache")
	if err != nil {
		t.Fatalf("docker: resolve apk cache directory: %v", err)
	}
	index, err := os.Stat(filepath.Join(dir, "APKINDEX.tar.gz"))
	if err != nil || index.Size() == 0 {
		t.Fatalf("docker: apk cache missing at %s: run sh adapter/docker/scripts/fetch-apk-cache.sh", dir)
	}
	return dir
}
