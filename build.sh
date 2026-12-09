#!/bin/sh
# Usage: ./build.sh [output]. GOOS and GOARCH select the target.
set -eu
cd "$(dirname "$0")"
out=${1:-memcp}
version=$(git describe --tags --always --dirty 2>/dev/null) || version=
[ -n "$version" ] || version=dev
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out" .
printf 'built %s (%s)\n' "$out" "$version" >&2
