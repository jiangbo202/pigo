#!/usr/bin/env bash
set -euo pipefail

go test -race ./...
go build -o "$RUNNER_TEMP/pigo" ./cmd/pigo
"$RUNNER_TEMP/pigo" --help >/dev/null
python3 scripts/verify_reliability.py "$RUNNER_TEMP/pigo"
go run ./examples/sdk
