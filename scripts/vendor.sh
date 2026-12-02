#!/usr/bin/env bash
# Re-vendor the Go dependencies and re-apply the local vendor patches
# (patches/*.patch, tcell: Screen.Capabilities); a plain `go mod vendor`
# drops them. Run after any go.mod change.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
(cd "$root/src" && go mod vendor)
for p in "$root"/patches/*.patch; do
	git -C "$root" apply --directory=src/vendor/github.com/gdamore/tcell/v3 "$p"
done
