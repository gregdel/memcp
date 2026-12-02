#!/bin/sh
set -eu
cd "$(dirname "$0")"
version=$(git describe --tags --always --dirty 2>/dev/null) || version=
[ -n "$version" ] || version=dev
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$version" -o memcp .
printf 'built ./memcp (%s)\n' "$version" >&2
