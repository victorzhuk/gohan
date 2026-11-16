package e2b

import (
	"net/http/httptest"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func newTestClient(t *testing.T, srv *httptest.Server) *client {
	t.Helper()
	return &client{baseURL: srv.URL, apiKey: "test-key", http: srv.Client()}
}

func typesExecRequest() types.ExecRequest {
	return types.ExecRequest{}
}
