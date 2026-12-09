#!/usr/bin/env bash
# Regenerate the checked-in surface snapshot under .apisnapshot/ and commit it in
# the same commit as the surface change. See VERSIONING.md.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

mkdir -p .apisnapshot
go run ./cmd/surface .apisnapshot
echo "Wrote surface snapshot to .apisnapshot/"
