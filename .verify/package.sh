#!/bin/sh
set -eu
# Run at module root on the release Mac. No upload or global installation.
test "$(go env GOOS)" = darwin
test "$(go env GOVERSION)" = go1.26.12 || { echo "RC requires Go 1.26.12" >&2; exit 1; }
mkdir -p dist bin
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
for target in darwin linux windows; do
  arch=amd64
  file=redispilot
  if [ "$target" = darwin ]; then arch=$(go env GOARCH); fi
  if [ "$target" = windows ]; then file=redispilot.exe; fi
  name=redispilot-1.0.0-rc.6-$target-$arch
  mkdir "$stage/$name"
  if [ "$target" = darwin ]; then
    CGO_ENABLED=1 go build -trimpath -o "bin/$file" .
    cp "bin/$file" "$stage/$name/"
  else
    CGO_ENABLED=0 GOOS="$target" GOARCH="$arch" go build -trimpath -o "$stage/$name/$file" .
  fi
  python3 .verify/notices.py "$stage/$name/$file"
  mkdir "$stage/$name/skills"
  cp -R skills/redispilot "$stage/$name/skills/"
  mkdir "$stage/$name/docs" "$stage/$name/examples"
  mkdir "$stage/$name/packaging"
  cp packaging/readers.example.json "$stage/$name/packaging/"
  cp docs/cover.png docs/demo.svg docs/guide.md docs/verification.md "$stage/$name/docs/"
  cp examples/compare.sh "$stage/$name/examples/"
  cp -R README.md README.en.md README.zh-CN.md QUICKSTART.md SECURITY.md CONTRIBUTING.md CANDIDATE.md packaging/compat/.mcp.json packaging/compat/.codex-plugin packaging/compat/.claude-plugin packaging/portable/*.json "$stage/$name/"
  COPYFILE_DISABLE=1 tar --no-xattrs -C "$stage" -czf "dist/$name.tar.gz" "$name"
done
(cd dist && shasum -a 256 redispilot-1.0.0-rc.6-*.tar.gz > SHA256SUMS-1.0.0-rc.6 && shasum -a 256 -c SHA256SUMS-1.0.0-rc.6)
