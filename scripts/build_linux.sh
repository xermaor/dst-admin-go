#!/bin/bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_ROOT="$(cd -- "$SCRIPT_DIR/.." && pwd)"

rm -f "$PROJECT_ROOT/dst-admin-go"
cd "$PROJECT_ROOT"
GOOS=linux GOARCH=amd64 go build -o "$PROJECT_ROOT/dst-admin-go" ./cmd/server
