//go:build full

package redis_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
)

// configureContainerRuntime mirrors adapter/postgres/internal/testctr;
// this module cannot import it before the published root ships the helper.
func configureContainerRuntime(t *testing.T) {
	t.Helper()
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TESTS_USE_PODMAN"))) {
	case "1", "true", "yes", "on":
	default:
		return
	}
	socket := strings.TrimSpace(os.Getenv("PODMAN_SOCKET"))
	if socket == "" {
		if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
			socket = filepath.Join(dir, "podman", "podman.sock")
		} else {
			socket = filepath.Join("/run", "user", strconv.Itoa(os.Getuid()), "podman", "podman.sock")
		}
	}
	if _, err := os.Stat(socket); err != nil {
		t.Fatalf("podman socket not found at %s (hint: systemctl --user enable --now podman.socket): %v", socket, err)
	}
	if os.Getenv("DOCKER_HOST") == "" {
		if err := os.Setenv("DOCKER_HOST", "unix://"+socket); err != nil {
			t.Fatalf("set DOCKER_HOST: %v", err)
		}
	}
	if os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE") == "" {
		if err := os.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", socket); err != nil {
			t.Fatalf("set TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE: %v", err)
		}
	}
}

func newRedisClient(t *testing.T) *goredis.Client {
	t.Helper()
	configureContainerRuntime(t)
	ctx := context.Background()
	container, err := tcredis.Run(ctx, "redis:7.4-alpine")
	if err != nil {
		t.Fatalf("redis container: %v", err)
	}
	t.Cleanup(func() { _ = container.Terminate(context.Background()) })
	endpoint, err := container.Endpoint(ctx, "")
	if err != nil {
		t.Fatalf("redis endpoint: %v", err)
	}
	client := goredis.NewClient(&goredis.Options{Addr: endpoint})
	t.Cleanup(func() { _ = client.Close() })
	return client
}
