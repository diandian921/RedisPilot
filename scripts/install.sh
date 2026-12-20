#!/bin/sh
# Install a local source build or an already verified, extracted archive.
set -eu
dest=${1:-"$HOME/.local/bin"}
case "$dest" in /*) ;; *) echo "Use an absolute destination directory" >&2; exit 2;; esac
[ "$#" -le 1 ] || exit 2
cd "$(dirname "$0")/.."
mkdir -p "$dest"
target="$dest/redispilot"
if [ -e "$target" ] || [ -L "$target" ]; then
  echo "Already exists. Choose another directory: $target" >&2
  exit 1
fi
tmp=$(mktemp -d "$dest/.redispilot-build.XXXXXXXX")
trap 'rm -f "$tmp/redispilot"; rmdir "$tmp"' EXIT
if test -f go.mod; then
  go build -trimpath -o "$tmp/redispilot" .
else
  cp ./redispilot "$tmp/redispilot"
fi
chmod 755 "$tmp/redispilot"
"$tmp/redispilot" -h >/dev/null 2>&1
ln "$tmp/redispilot" "$target"
printf 'Installed %s\n' "$target"
