#!/usr/bin/env bash
set -euo pipefail

go mod verify

unformatted="$(gofmt -s -l .)"
if [ -n "$unformatted" ]; then
  echo "Unformatted Go files:"
  echo "$unformatted"
  echo "Run 'make fmt' to fix formatting."
  exit 1
fi
