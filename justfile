# Command inventory for the gohan workspace. `just --list` prints every recipe.

set default-list
set positional-arguments
set shell := ["bash", "-eu", "-o", "pipefail", "-c"]

modfmt := "{{.Dir}}"

# Build every workspace module from go list -m
build:
    #!/usr/bin/env bash
    set -euo pipefail
    inventory="$(go list -m -f '{{modfmt}}')"
    [ -n "$inventory" ] || { echo "build: empty module inventory" >&2; exit 1; }
    for dir in $inventory; do
      echo "build: $dir"
      go -C "$dir" build -p 2 ./... || exit $?
    done

# Generate the types index from docs
spec-types:
    python3 tools/gen_types_index.py

# Spec coverage report across all modules (extra flags after --)
spec-coverage *args:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ "${1:-}" = "--" ]; then shift; fi
    python3 tools/spec_legs.py coverage | python3 tools/spec_coverage.py "$@"

# Check scenario provenance and the overview ledger
spec-ledger:
    python3 tools/spec_coverage.py --check-provenance --check-overview --overview docs/overview.md

# Spec gate across all modules (first argument overrides the milestone, default M4)
spec-gate gate="M4":
    #!/usr/bin/env bash
    set -euo pipefail
    python3 tools/spec_legs.py gate | python3 tools/spec_coverage.py --gate "${1:-M4}"

# Release qualification: storage full lanes non-short (PostgreSQL bloat soak, Redis)
spec-qualification:
    python3 tools/spec_legs.py qualification

# Regenerate the types index, then run the ordered spec gate
spec: spec-types spec-ledger spec-gate

# Compare every module with the stable tag before HEAD
api-check:
    #!/usr/bin/env bash
    set -euo pipefail
    timeout 300s go run -p 2 ./tools/apigencheck
    compared=0
    for dir in . adapter/*; do
      [ -f "$dir/go.mod" ] || continue
      mod=$(sed -n 's/^module //p' "$dir/go.mod")
      tag=$(timeout 30s go run -p 2 ./tools/release api-baseline --dir "$dir" --tag "${RELEASE_TAG:-}") || exit $?
      if [ -z "$tag" ]; then continue; fi
      echo "api:check: $mod: diffing HEAD against $tag"
      timeout 180s go run -p 2 ./tools/apicheck -dir "$dir" -tag "$tag"
      compared=$((compared+1))
    done
    [ "$compared" -gt 0 ] || { echo "api:check: no module was compared against a baseline" >&2; exit 1; }

# Verify release readiness of eligible adapter modules from isolated copies (no tag, no publication); an incomplete sweep is reported
adapters-verify *args:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ "${1:-}" = "--" ]; then shift; fi
    go run ./tools/adapterverify "$@"

# Run linters (extra flags after --)
lint *args:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ "${1:-}" = "--" ]; then shift; fi
    golangci-lint run "$@"
    go run ./tools/lintbudget
    inventory="$(go list -m -f '{{modfmt}}')"
    [ -n "$inventory" ] || { echo "lint: empty module inventory" >&2; exit 1; }
    root="$(pwd)"
    for dir in $inventory; do
      case "$dir" in
        "$root" | "$root/examples" | "$root/adapter/redis") continue ;;
      esac
      echo "lint: $dir"
      (cd "$dir" && golangci-lint run -c "$root/.golangci.yml" ./... "$@") || exit $?
    done
    (cd examples && golangci-lint run -c .golangci.yml --build-tags full ./... "$@")
    go run ./tools/examplelint
    go -C adapter/postgres run ./internal/lint/cmd/pgtxlint ../../examples/...
    "{{just_executable()}}" lint-redis -- "$@"

# Lint the redis adapter module from its own directory
lint-redis *args:
    #!/usr/bin/env bash
    set -euo pipefail
    if [ "${1:-}" = "--" ]; then shift; fi
    cd adapter/redis
    golangci-lint run -c ../../.golangci.yml ./... "$@"

# Run short unit tests (first argument: -run filter, second: root package)
test filter="" pkg="./...":
    #!/usr/bin/env bash
    set -euo pipefail
    run=()
    if [ -n "$1" ]; then run=(-run "$1"); fi
    go test -timeout 2m -short -p 2 "${run[@]}" "${2:-./...}"
    go -C adapter/otel test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/mcp test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/openfeature test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/openai test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/anthropic test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/eino test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/httpapi test -timeout 10m -short -p 2 "${run[@]}" ./...
    go -C adapter/adkgo test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/docker test -timeout 10m -short -p 2 "${run[@]}" ./...
    go -C adapter/e2b test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/jev test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/cel test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/lispico test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/langfuse test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/agui test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/postgres test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C adapter/redis test -timeout 2m -short -p 2 "${run[@]}" ./...
    go -C examples test -timeout 2m -short -p 2 "${run[@]}" ./...

# Run the store conformance suites under testcontainers (needs Docker)
test-full:
    go -C adapter/postgres test -timeout 30m -tags full -p 2 -skip TestBloatSoak ./...
    go -C adapter/redis test -timeout 30m -tags full -p 2 ./...
    go -C examples test -timeout 10m -tags full -p 2 ./...

# Dedicated 1M-cycle bloat qualification lane (non-short; needs Docker)
test-bloat:
    go -C adapter/postgres test -timeout 30m -tags full -p 2 -run '^TestBloatSoak$' ./...

# Deep property sweep across the root module (first argument: draw count, default 1000); -run selects the properties, and packages without one only compile
test-properties rapid_checks="1000":
    RAPID_CHECKS="${1:-1000}" go test -count=1 -timeout 10m -p 2 -parallel 2 -run 'Property$' ./...

# Start disposable pinned Kafka, Temporal and Zeebe engines on loopback (LIVE_* env on stdout)
live-engines:
    python3 tools/live_engines.py up

# Stop and remove the disposable live engines
live-engines-down:
    python3 tools/live_engines.py down

# Run the examples module tests
examples-test:
    go -C examples test -timeout 2m -short -p 2 ./...

# Run short unit tests with the race detector
test-race:
    #!/usr/bin/env bash
    set -euo pipefail
    export GOMAXPROCS=2
    go test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/otel test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/mcp test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/openfeature test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/openai test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/anthropic test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/eino test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/httpapi test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/adkgo test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/docker test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/e2b test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/jev test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/cel test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/lispico test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/langfuse test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/agui test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/postgres test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C adapter/redis test -timeout 10m -race -short -p 2 -parallel 2 ./...
    go -C examples test -timeout 10m -race -short -p 2 -parallel 2 ./...

# Run benchmarks once each
bench:
    go test -timeout 10m -run '^$' -bench . -benchtime=1x ./...

# Run the Python gate tools' own tests
tools-test:
    timeout 2m python3 -B -m unittest discover -s tools -p '*_test.py'

# Run each shipped example main offline (first argument overrides the example list)
examples-run *dirs="quickstart excursions kafka-refunds temporal-travel camunda-invoice data-analyst research-report support-triage invoice-extraction ops-agent pr-review catalog-enrichment":
    #!/usr/bin/env bash
    set -euo pipefail
    dirs=("$@")
    if [ "${#dirs[@]}" -eq 1 ] && [[ "${dirs[0]}" == *" "* ]]; then
      read -r -a dirs <<< "${dirs[0]}"
    fi
    for dir in "${dirs[@]}"; do
      echo "examples:run: $dir"
      timeout 2m go -C examples run ./"$dir"
    done

# Run govulncheck in every workspace module from go list -m
security-scan:
    #!/usr/bin/env bash
    set -euo pipefail
    inventory="$(go list -m -f '{{modfmt}}')"
    [ -n "$inventory" ] || { echo "security:scan: empty module inventory" >&2; exit 1; }
    for dir in $inventory; do
      echo "security:scan: $dir"
      go -C "$dir" run golang.org/x/vuln/cmd/govulncheck@v1.8.0 ./... || exit $?
    done

# Run the base/head performance regression gate (first argument: base, second: head)
bench-gate base="HEAD~1" head="HEAD":
    go run ./tools/performance_gate.go --base "${1:-HEAD~1}" --head "${2:-HEAD}" --baselines core/performance_baselines.json
    go run ./tools/loadgate
