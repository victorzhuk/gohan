package docker

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// configureContainerRuntime points the Docker client at the local
// Podman socket when TESTS_USE_PODMAN is truthy, so the same suite can
// exercise the adapter against Podman's daemon without touching
// production client code. Already-set variables stay untouched, unset
// ones default to the user socket, and a missing socket fails with the
// enable hint.
func configureContainerRuntime(t *testing.T) {
	t.Helper()
	if !testsWithPodman() {
		return
	}
	socket := os.Getenv("PODMAN_SOCKET")
	if socket == "" {
		if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
			socket = filepath.Join(dir, "podman", "podman.sock")
		} else {
			socket = filepath.Join("/run", "user", strconv.Itoa(os.Getuid()), "podman", "podman.sock")
		}
	}
	if _, err := os.Stat(socket); err != nil {
		t.Fatalf("podman socket %s unavailable: %v; hint: systemctl --user enable --now podman.socket", socket, err)
	}
	if os.Getenv("DOCKER_HOST") == "" {
		t.Setenv("DOCKER_HOST", "unix://"+socket)
	}
	if os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE") == "" {
		t.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", socket)
	}
}

// testsWithPodman reports the truthy TESTS_USE_PODMAN spellings:
// 1, true, yes, on, case-insensitive over trimmed spaces.
func testsWithPodman() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TESTS_USE_PODMAN"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}
