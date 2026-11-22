package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/victorzhuk/gohan/adapter/httpapi"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// TestEntropyFailClosed swaps the process-global entropy source, so it stays
// serial and restores before any other test issues requests.
func TestEntropyFailClosed(t *testing.T) {
	restore := httpapi.SetEntropySource(func([]byte) (int, error) {
		return 0, errors.New("fixture: entropy unavailable")
	})
	t.Cleanup(restore)

	model := &scriptedModel{
		profile: types.ModelProfile{Name: "native"},
		turns:   []modelTurn{textTurn(1)},
	}
	f := newFixture(t, model)

	res := f.doJSON(t, http.MethodGet, "/healthz", nil)
	assertProblem(t, res, http.StatusInternalServerError, "gohan.internal")

	const opKey = "entropy:chat:invoke"
	body, err := json.Marshal(map[string]any{
		"message": map[string]any{
			"role":   "user",
			"blocks": []map[string]any{{"type": "text", "text": "hi"}},
		},
	})
	if err != nil {
		t.Fatalf("marshal invoke body: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, f.http.URL+"/flows/chat/invoke", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("new invoke request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", opKey)
	invoke := f.do(t, req)
	defer func() { _ = invoke.Body.Close() }()
	assertProblem(t, invoke, http.StatusInternalServerError, "gohan.internal")

	if _, err := f.runs.ByOperation(context.Background(), f.principal.Tenant, opKey); !errors.Is(err, stores.ErrRunNotFound) {
		t.Fatalf("ByOperation = %v, want stores.ErrRunNotFound", err)
	}
}
