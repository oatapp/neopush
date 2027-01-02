#!/usr/bin/env bash
set -euo pipefail

if ! command -v node >/dev/null 2>&1; then
  echo "Skipping web JS syntax check: node is not installed."
  exit 0
fi

if [ "$#" -gt 0 ]; then
  files=("$@")
else
  mapfile -t files < <(find web -type f -name '*.js' | sort)
fi

if [ "${#files[@]}" -eq 0 ]; then
  exit 0
fi

node --check "${files[@]}"
