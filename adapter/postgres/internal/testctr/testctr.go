// Package testctr points the container tests at rootless Podman when
// TESTS_USE_PODMAN is truthy.
//
// The same helper is duplicated in adapter/redis and examples/testinfra:
// the adapter modules build against the published root module and cannot
// import a root helper before a version carrying it ships.
package testctr

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Configure resolves the rootless Podman socket and fills the Docker-facing
// variables testcontainers reads: DOCKER_HOST as unix://<socket> and
// TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE as <socket>, each only when still
// empty. Falsy or unset TESTS_USE_PODMAN changes nothing; existing values
// are never overwritten.
func Configure() error {
	if !podmanEnabled() {
		return nil
	}
	socket, err := podmanSocket()
	if err != nil {
		return err
	}
	if os.Getenv("DOCKER_HOST") == "" {
		if err := os.Setenv("DOCKER_HOST", "unix://"+socket); err != nil {
			return fmt.Errorf("set DOCKER_HOST: %w", err)
		}
	}
	if os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE") == "" {
		if err := os.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", socket); err != nil {
			return fmt.Errorf("set TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE: %w", err)
		}
	}
	return nil
}

func podmanEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TESTS_USE_PODMAN"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func podmanSocket() (string, error) {
	if socket := strings.TrimSpace(os.Getenv("PODMAN_SOCKET")); socket != "" {
		return statSocket(socket)
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return statSocket(filepath.Join(dir, "podman", "podman.sock"))
	}
	return statSocket(filepath.Join("/run", "user", strconv.Itoa(os.Getuid()), "podman", "podman.sock"))
}

func statSocket(path string) (string, error) {
	if _, err := os.Stat(path); err != nil {
		return "", fmt.Errorf("podman socket not found at %s (hint: systemctl --user enable --now podman.socket): %w", path, err)
	}
	return path, nil
}
