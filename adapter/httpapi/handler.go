package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"

	"github.com/victorzhuk/gohan/adapter/httpapi/gen"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

// maxBodyBytes caps request bodies so oversized payloads surface as a 413
// problem instead of an unbounded read.
const maxBodyBytes = 8 << 20

type AuthPrincipal = types.Principal

type AuthCredential = types.Credential

type Authenticator func(r *http.Request) (AuthPrincipal, AuthCredential, error)

type api struct {
	stack *gohan.Stack
	auth  Authenticator
	srv   *gen.Server
}

var (
	_ gen.Handler    = (*api)(nil)
	_ gen.RawHandler = (*api)(nil)
)

func NewHandler(stack *gohan.Stack, auth Authenticator) http.Handler {
	if stack == nil {
		panic("httpapi: stack is required")
	}
	if auth == nil {
		panic("httpapi: authenticator is required")
	}
	h := &api{stack: stack, auth: auth}
	srv, err := gen.NewServer(h, h,
		gen.WithErrorHandler(errorHandler),
		gen.WithNotFound(notFoundProblem),
		gen.WithMethodNotAllowed(methodNotAllowedProblem),
	)
	if err != nil {
		panic(fmt.Sprintf("httpapi: server: %v", err))
	}
	h.srv = srv
	return h
}

func (a *api) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p, cred, err := a.auth(r)
	if err != nil || p.Subject == "" || p.Tenant == "" {
		writeProblem(w, types.ProblemOf(types.ErrNoPrincipal))
		return
	}
	ctx := gohan.WithPrincipal(r.Context(), p)
	ctx = gohan.WithCredential(ctx, cred)
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		k, kerr := synthKey()
		if kerr != nil {
			writeProblem(w, types.ProblemOf(kerr))
			return
		}
		key = k
	}
	ctx = gohan.WithIdempotencyKey(ctx, key)
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	a.srv.ServeHTTP(w, r.WithContext(ctx))
}

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func synthKey() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("synthesize idempotency key: %w", err)
	}
	return hex.EncodeToString(b), nil
}
