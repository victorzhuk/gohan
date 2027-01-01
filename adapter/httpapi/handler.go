package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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

// ErrAuthUnavailable marks an authenticator infrastructure failure. A host
// wraps its authenticator infrastructure failure with this sentinel and the
// transport answers a fixed 503 without the cause.
var ErrAuthUnavailable = errors.New("httpapi: authenticator unavailable")

type api struct {
	stack *gohan.Stack
	auth  Authenticator
	srv   *gen.Server
}

var (
	_ gen.Handler         = (*api)(nil)
	_ gen.RawHandler      = (*api)(nil)
	_ gen.SecurityHandler = (*api)(nil)
)

// HandlePrincipal accepts a routed request whose principal the host
// Authenticator already bound in ServeHTTP; the generated security hook
// never replaces that lookup.
func (a *api) HandlePrincipal(ctx context.Context, _ gen.OperationName, _ gen.Principal) (context.Context, error) {
	if _, ok := gohan.PrincipalFrom(ctx); !ok {
		return nil, types.ErrNoPrincipal
	}
	return ctx, nil
}

func NewHandler(stack *gohan.Stack, auth Authenticator) http.Handler {
	if stack == nil {
		panic("httpapi: stack is required")
	}
	if auth == nil {
		panic("httpapi: authenticator is required")
	}
	h := &api{stack: stack, auth: auth}
	srv, err := gen.NewServer(h, h, h,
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
	if err != nil {
		if errors.Is(err, ErrAuthUnavailable) {
			authenticatorUnavailableProblem(w)
			return
		}
		writeProblem(w, types.ProblemOf(types.ErrNoPrincipal))
		return
	}
	if p.Subject == "" || p.Tenant == "" {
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

// entropySource stands in for crypto/rand.Read so tests can force entropy
// exhaustion through the same code path.
var entropySource = rand.Read

func randHex(n int) string {
	b := make([]byte, n)
	if _, err := entropySource(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func synthKey() (string, error) {
	b := make([]byte, 8)
	if _, err := entropySource(b); err != nil {
		return "", fmt.Errorf("synthesize idempotency key: %w", err)
	}
	return hex.EncodeToString(b), nil
}
