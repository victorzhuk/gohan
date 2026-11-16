package e2b

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// TestEnvDSpike observes the live envd data plane; it is the harness
// for the blocked spike task and needs a live E2B credential.
func TestEnvDSpike(t *testing.T) {
	if testing.Short() || os.Getenv("E2B_API_KEY") == "" {
		t.Skip("gohan: envd spike needs a live E2B credential; skipped")
	}
	if os.Getenv("E2B_TEMPLATE") == "" {
		t.Skip("gohan: envd spike needs E2B_TEMPLATE configured; skipped")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	opts := []Option{
		WithAPIKey(os.Getenv("E2B_API_KEY")),
		WithTemplate(os.Getenv("E2B_TEMPLATE")),
	}
	if d := os.Getenv("E2B_DOMAIN"); d != "" {
		opts = append(opts, WithSandboxDomain(d))
	}
	if u := os.Getenv("E2B_API_URL"); u != "" {
		opts = append(opts, WithAPIURL(u))
	}
	s, err := New(opts...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	w, err := s.Open(ctx, "", types.SandboxPolicy{})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = w.Close(context.Background()) }()

	res, err := w.Exec(ctx, types.ExecRequest{Argv: []string{"echo", "spike"}})
	if err != nil {
		t.Fatalf("Exec: %v", err)
	}
	t.Logf("exec exit=%d stdout=%q seconds=%f", res.ExitCode, res.Stdout, res.Seconds)

	content := []byte("spike-payload")
	if err := w.Put(ctx, "spike.txt", bytes.NewReader(content)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	rc, err := w.Get(ctx, "spike.txt")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	got := make([]byte, len(content))
	_, err = rc.Read(got)
	_ = rc.Close()
	if err != nil || !bytes.Equal(got, content) {
		t.Errorf("round-trip got %q err %v", got, err)
	}

	ref, err := w.Snapshot(ctx)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	t.Logf("snapshot ref %s", ref)
}
