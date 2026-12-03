#!/usr/bin/env bash
# Type-check Darwin test sources and cross-build the Go programs without running them.
set -euo pipefail
cd "$(dirname "$0")"
export GOOS=darwin CGO_ENABLED=0
for GOARCH in arm64 amd64; do
  export GOARCH
  printf 'Darwin %s: go vet ./...\n' "$GOARCH"
  go vet ./...
  printf 'Darwin %s: go build ./cmd/...\n' "$GOARCH"
  go build -buildvcs=false -o /dev/null ./cmd/...
done
