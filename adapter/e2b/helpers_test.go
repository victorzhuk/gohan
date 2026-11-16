package e2b

import (
	"net/http/httptest"
	"testing"
)

func newTestClient(t *testing.T, srv *httptest.Server) *client {
	t.Helper()
	return &client{baseURL: srv.URL, apiKey: "test-key", http: srv.Client()}
}

func testWorkspace(t *testing.T, ctrl *httptest.Server, envdSrv *httptest.Server) *workspace {
	t.Helper()
	e := newEnvdClient("sb-1", "tok", envdDomain(envdSrv))
	e.base = envdSrv.URL
	return &workspace{c: newTestClient(t, ctrl), id: "sb-1", envd: e}
}

func envdDomain(srv *httptest.Server) string {
	return srv.Listener.Addr().String()
}
