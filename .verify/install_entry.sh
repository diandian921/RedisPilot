#!/bin/sh
# Exercise the public package name from this checkout with a private GOBIN.
set -eu
dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
GOBIN="$dir" go install github.com/diandian921/RedisPilot/cmd/redispilot
"$dir/redispilot" -dir "$dir/state" list | grep -q '"connections"'
