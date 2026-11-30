#!/usr/bin/env bash
# Re-vendor the Go dependencies and re-apply the local vendor patches
# (patches/*.patch hold the tcell Capabilities bitfield; a plain
# `go mod vendor` drops them). Run after any go.mod change.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
(cd "$root/src" && go mod vendor)
git -C "$root" apply --directory=src/vendor/github.com/gdamore/tcell/v3 "$root"/patches/0001-*.patch
