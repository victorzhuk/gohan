package sandboxtest

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// workspaceLifecycle proves Put/Get, Snapshot, Enumerate, CloseByRef and
// Close retry at the shared seam.
func workspaceLifecycle(t *testing.T, f Factory) {
	t.Helper()
	ctx := context.Background()
	sb := f.Sandbox(t)
	p := types.SandboxPolicy{Lifecycle: types.PerCall}
	w, err := sb.Open(ctx, "", p)
	if err != nil {
		t.Fatalf("open workspace: %v", err)
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = w.Close(ctx)
		}
	})

	const payload = "sandboxtest payload\n"
	if err := w.Put(ctx, "/tmp/sandboxtest.txt", strings.NewReader(payload)); err != nil {
		t.Fatalf("put: %v", err)
	}
	rc, err := w.Get(ctx, "/tmp/sandboxtest.txt")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	body, readErr := io.ReadAll(rc)
	closeErr := rc.Close()
	if readErr != nil {
		t.Fatalf("read: %v", readErr)
	}
	if closeErr != nil {
		t.Fatalf("close file: %v", closeErr)
	}
	if string(body) != payload {
		t.Fatalf("get = %q, want %q", body, payload)
	}

	snap, err := w.Snapshot(ctx)
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if snap == "" {
		t.Fatal("snapshot returned an empty ref")
	}

	res, ok := sb.(types.SandboxResources)
	if !ok {
		t.Fatal("sandbox does not implement types.SandboxResources")
	}
	refs, err := res.Enumerate(ctx)
	if err != nil {
		t.Fatalf("enumerate: %v", err)
	}
	if slices.Contains(refs, snap) {
		if err := res.CloseByRef(ctx, snap); err != nil {
			t.Fatalf("close snapshot by ref: %v", err)
		}
		refs, err = res.Enumerate(ctx)
		if err != nil {
			t.Fatalf("enumerate after snapshot close: %v", err)
		}
		if slices.Contains(refs, snap) {
			t.Fatalf("closed snapshot %s still enumerated", snap)
		}
	}

	other, err := sb.Open(ctx, "", p)
	if err != nil {
		t.Fatalf("open other workspace: %v", err)
	}
	otherRes, ok := other.(types.WorkspaceResource)
	if !ok {
		t.Fatalf("open returned %T without types.WorkspaceResource", other)
	}
	otherRef := otherRes.ResourceRef()
	refs, err = res.Enumerate(ctx)
	if err != nil {
		t.Fatalf("enumerate other: %v", err)
	}
	if !slices.Contains(refs, otherRef) {
		t.Fatalf("enumerate = %v, want %s", refs, otherRef)
	}
	if err := res.CloseByRef(ctx, otherRef); err != nil {
		t.Fatalf("close by ref %s: %v", otherRef, err)
	}
	refs, err = res.Enumerate(ctx)
	if err != nil {
		t.Fatalf("enumerate after close by ref: %v", err)
	}
	if slices.Contains(refs, otherRef) {
		t.Fatalf("closed ref %s still enumerated", otherRef)
	}
	if err := other.Close(ctx); err != nil {
		t.Fatalf("close retry after close by ref: %v", err)
	}

	if err := w.Close(ctx); err != nil {
		t.Fatalf("close: %v", err)
	}
	closed = true
	if err := w.Close(ctx); err != nil {
		t.Fatalf("close retry: %v", err)
	}
}
