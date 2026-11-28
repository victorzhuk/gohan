# ADR-0222: `pgregory.net/rapid` as a test-only dependency of the root module

Status: accepted · Origin: rapid integration grill (2026-11-28)

## Decision

The root module (`core`, `std`, `testkit`) requires `pgregory.net/rapid` v1.3.0 for property-based tests. No shipped package imports it: a depguard rule denies `pgregory.net/rapid` outside `_test.go` files. ADR-0033 and ADR-0056 continue to bind every shipped package of the root module to the standard library.

## Context and evidence

Generated-input tests need typed generators and automatic shrinking. The standard library offers a seed corpus and coverage-guided fuzzing through `testing.F`; `testing/quick` has no shrinking. The [Go module reference](https://go.dev/ref/mod#go-mod-vendor) states that packages imported only by tests of packages outside the main module are not included in a build or in `go mod vendor`. Property tests were already part of the testing strategy (`docs/design/testing.md` §11) without a library to run them.

## Consequences

`docs/design/architecture.md` §5 notes the test-only dependency beside the stdlib-only baseline. `docs/design/testing.md` §11 records the conventions. Consumers do not compile rapid as part of gohan; it can appear in their module graph and checksums.
