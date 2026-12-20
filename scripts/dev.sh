#!/bin/sh
# Never resolve redispilot using the user's PATH.
set -eu
cd "$(dirname "$0")/.."
umask 077
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
go build -o "$root/redispilot" .
"$root/redispilot" -dir "$root/state" serve
