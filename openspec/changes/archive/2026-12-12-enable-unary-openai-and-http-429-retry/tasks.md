## 1. Adapter wire

- [x] 1.1 Exercise `model.openai-unary-completion` and `model.openai-unary-refusal` through the OpenAI provider and loopback HTTP endpoint.

## 2. Retry policy

- [x] 2.1 Exercise `chains.http-429-retry-opt-in`, including default behavior, other failures, and retry refusal after a chunk.

## 3. Qualification

- [x] 3.1 Regenerate the types index and verify lint, specs, API compatibility and workspace tests.
- [x] 3.2 Verify the consumer with the released root module and OpenAI adapter.

## Apply evidence

- **3.2:** Verified in fresh modules with `GOWORK=off`, `GOPROXY=https://proxy.golang.org` and `GOSUMDB=sum.golang.org`: `go get github.com/victorzhuk/gohan/core@v0.4.7` (`4d91fbb3e54b0ad3bfa2e13c8559111f4778ed1f`) and `go get github.com/victorzhuk/gohan/adapter/openai@v0.1.4` (`6a189615ad734e8964d60b63d1b4b75c9868caeb`, pinning root `v0.4.6`) resolved and built with no replacements.
