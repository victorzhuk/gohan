// Package agui implements the AG-UI protocol transport for gohan agent
// runs, exposing the run event stream as AG-UI messages.
//
// Identity boundary: one server instance serves one principal.
// WithPrincipal names the principal attached to every run of that
// instance, and the adapter never resolves a per-request principal. The
// hosting application authenticates and authorizes every request before
// it reaches any AG-UI SSE or WebSocket handler, and authorizes the caller
// for the configured principal and the requested thread or run. A host
// serving several principals needs separately scoped server instances.
package agui
