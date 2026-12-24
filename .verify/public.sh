#!/bin/sh
# Public source checks. No client credentials, historical archives or Docker.
set -eu
export PYTHONDONTWRITEBYTECODE=1
py=${PYTHON:-python3}
"$py" -c 'import sys; assert sys.version_info >= (3,11); sys.exit(0 if __debug__ else 1)'
test -z "$(gofmt -l main.go cmd internal skills/embed.go)"
go mod verify
go vet ./...
sh .verify/install_entry.sh
go test -race -count=1 -timeout=210s ./...
for f in .verify/quality_test.py tests/answers_test.py tests/skill_events_test.py tests/readers_test.py tests/deploy_test.py tests/workflow_test.py; do
  "$py" "$f"
done
"$py" .verify/release_version.py
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
if [ "$(go env GOOS)" = darwin ]; then
  for arch in amd64 arm64; do
    "$py" -B .verify/macos.py "$arch" "$root/redispilot-$arch"
  done
fi
sh scripts/install.sh "$root/local bin"
if sh scripts/install.sh "$root/local bin"; then exit 1; fi
"$root/local bin/redispilot" -dir "$root/state" list
echo "PASS public"
