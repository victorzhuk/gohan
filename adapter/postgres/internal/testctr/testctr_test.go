package testctr

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	dockerHostSentinel = "unix:///run/user/9999/docker.sock"
	overrideSentinel   = "/run/user/9999/docker.sock"
)

func socketStub(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "podman.sock")
	if err := os.WriteFile(path, nil, 0o666); err != nil {
		t.Fatalf("write socket stub: %v", err)
	}
	return path
}

func TestConfigure(t *testing.T) {
	t.Run("falsy_leaves_env_untouched", func(t *testing.T) {
		cases := []struct{ name, value string }{
			{"unset", ""},
			{"zero", "0"},
			{"false", "false"},
			{"no", "no"},
			{"off", "off"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("TESTS_USE_PODMAN", tc.value)
				t.Setenv("DOCKER_HOST", dockerHostSentinel)
				t.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", overrideSentinel)

				if err := Configure(); err != nil {
					t.Fatalf("Configure: %v", err)
				}
				if got := os.Getenv("DOCKER_HOST"); got != dockerHostSentinel {
					t.Fatalf("DOCKER_HOST = %q, want %q", got, dockerHostSentinel)
				}
				if got := os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE"); got != overrideSentinel {
					t.Fatalf("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE = %q, want %q", got, overrideSentinel)
				}
			})
		}
	})

	t.Run("truthy_sets_both_variables", func(t *testing.T) {
		socket := socketStub(t)
		for _, value := range []string{"1", "true", "yes", "on", "TRUE", " Yes "} {
			t.Run(value, func(t *testing.T) {
				t.Setenv("TESTS_USE_PODMAN", value)
				t.Setenv("PODMAN_SOCKET", socket)
				t.Setenv("DOCKER_HOST", "")
				t.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", "")

				if err := Configure(); err != nil {
					t.Fatalf("Configure: %v", err)
				}
				if got := os.Getenv("DOCKER_HOST"); got != "unix://"+socket {
					t.Fatalf("DOCKER_HOST = %q, want %q", got, "unix://"+socket)
				}
				if got := os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE"); got != socket {
					t.Fatalf("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE = %q, want %q", got, socket)
				}
			})
		}
	})

	t.Run("existing_values_preserved", func(t *testing.T) {
		t.Setenv("TESTS_USE_PODMAN", "yes")
		t.Setenv("PODMAN_SOCKET", socketStub(t))
		t.Setenv("DOCKER_HOST", dockerHostSentinel)
		t.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", overrideSentinel)

		if err := Configure(); err != nil {
			t.Fatalf("Configure: %v", err)
		}
		if got := os.Getenv("DOCKER_HOST"); got != dockerHostSentinel {
			t.Fatalf("DOCKER_HOST = %q, want %q", got, dockerHostSentinel)
		}
		if got := os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE"); got != overrideSentinel {
			t.Fatalf("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE = %q, want %q", got, overrideSentinel)
		}
	})

	t.Run("missing_socket_fails_naming_path", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "missing.sock")
		t.Setenv("TESTS_USE_PODMAN", "on")
		t.Setenv("PODMAN_SOCKET", missing)

		err := Configure()
		if err == nil {
			t.Fatal("Configure succeeded, want missing-socket error")
		}
		if !strings.Contains(err.Error(), missing) {
			t.Fatalf("error %q does not name %q", err, missing)
		}
		if !strings.Contains(err.Error(), "systemctl --user enable --now podman.socket") {
			t.Fatalf("error %q does not carry the enable hint", err)
		}
	})

	t.Run("xdg_fallback", func(t *testing.T) {
		socket := filepath.Join(t.TempDir(), "podman", "podman.sock")
		if err := os.MkdirAll(filepath.Dir(socket), 0o777); err != nil {
			t.Fatalf("mkdir socket dir: %v", err)
		}
		if err := os.WriteFile(socket, nil, 0o666); err != nil {
			t.Fatalf("write socket stub: %v", err)
		}
		t.Setenv("TESTS_USE_PODMAN", "1")
		t.Setenv("PODMAN_SOCKET", "")
		t.Setenv("XDG_RUNTIME_DIR", filepath.Dir(filepath.Dir(socket)))
		t.Setenv("DOCKER_HOST", "")
		t.Setenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE", "")

		if err := Configure(); err != nil {
			t.Fatalf("Configure: %v", err)
		}
		if got := os.Getenv("DOCKER_HOST"); got != "unix://"+socket {
			t.Fatalf("DOCKER_HOST = %q, want %q", got, "unix://"+socket)
		}
		if got := os.Getenv("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE"); got != socket {
			t.Fatalf("TESTCONTAINERS_DOCKER_SOCKET_OVERRIDE = %q, want %q", got, socket)
		}
	})
}
