#!/usr/bin/env bash
# Type-check Darwin test sources and cross-build the Go programs without running them.
set -euo pipefail
cd "$(dirname "$0")"
export GOOS=darwin GOARCH=arm64 CGO_ENABLED=0
echo 'Darwin arm64: go vet ./...'
go vet ./...
echo 'Darwin arm64: go build ./cmd/...'
go build -buildvcs=false -o /dev/null ./cmd/...
