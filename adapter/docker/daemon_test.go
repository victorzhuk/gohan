package docker

import (
	"context"
	"testing"
	"time"
)

func newTestSandbox(t *testing.T) *Sandbox {
	t.Helper()
	sb, err := New(context.Background(), "")
	if err != nil {
		t.Skipf("docker daemon unavailable: %v", err)
	}
	t.Cleanup(func() { _ = sb.c.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	if err := sb.c.ensureBaseImage(ctx, apkCacheDir(t)); err != nil {
		t.Fatalf("docker: provision base image: %v", err)
	}
	return sb
}
