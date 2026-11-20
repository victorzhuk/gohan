package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
)

func TestOversizeRequestBodyRefused(t *testing.T) {
	handler, err := NewHandler(
		WithPrincipalSource(testPrincipal),
		WithStores(stores.NewMemoryRuns(), stores.NewMemoryEventLog()),
	)
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	oversize := bytes.Repeat([]byte("x"), (1<<20)+1)
	resp, err := http.Post(srv.URL, "application/json", bytes.NewReader(oversize))
	if err != nil {
		t.Fatalf("Post: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 for an oversize body", resp.StatusCode)
	}
	var payload struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("response %q is not a JSON-RPC error: %v", body, err)
	}
	if payload.Error.Code != -32000 {
		t.Errorf("error code = %d, want -32000", payload.Error.Code)
	}
	if !strings.Contains(payload.Error.Message, "request body exceeds 1048576 bytes") {
		t.Errorf("error message %q does not name the limit", payload.Error.Message)
	}

	small := []byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`)
	resp2, err := http.Post(srv.URL, "application/json", bytes.NewReader(small))
	if err != nil {
		t.Fatalf("Post small: %v", err)
	}
	defer func() { _ = resp2.Body.Close() }()
	if resp2.StatusCode == http.StatusRequestEntityTooLarge {
		t.Fatalf("small body refused as oversize")
	}
}
