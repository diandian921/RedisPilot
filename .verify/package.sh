#!/bin/sh
set -eu
# Run at module root on the release Mac. No upload or global installation.
test "$(go env GOOS)" = darwin
test "$(go env GOVERSION)" = go1.26.12 || { echo "RC requires Go 1.26.12" >&2; exit 1; }
version=$(python3 -B .verify/release_version.py)
mkdir -p dist bin
stage=$(mktemp -d dist/stage.XXXXXXXX)
trap 'rm -rf "$stage"' EXIT
host=$(go env GOARCH)
for target in darwin linux windows; do
 for arch in amd64 arm64; do
  file=redispilot
  if [ "$target" = windows ]; then file=redispilot.exe; fi
  name=redispilot-$version-$target-$arch
  mkdir "$stage/$name"
  if [ "$target" = darwin ]; then
    CGO_ENABLED=1 GOARCH="$arch" go build -trimpath -o "$stage/$name/$file" .
    if [ "$arch" = "$host" ]; then cp "$stage/$name/$file" "bin/$file"; fi
  else
    CGO_ENABLED=0 GOOS="$target" GOARCH="$arch" go build -trimpath -o "$stage/$name/$file" .
  fi
  python3 .verify/notices.py "$stage/$name/$file"
  mkdir "$stage/$name/skills"
  cp -R skills/redispilot "$stage/$name/skills/"
  mkdir "$stage/$name/docs" "$stage/$name/examples"
  mkdir "$stage/$name/packaging" "$stage/$name/scripts"
  cp scripts/install.sh "$stage/$name/scripts/"
  cp CHANGELOG.md ROADMAP.md "$stage/$name/"
  cp packaging/readers.example.json "$stage/$name/packaging/"
  cp docs/cover.png docs/demo.svg docs/guide.md docs/verification.md "$stage/$name/docs/"
  cp examples/compare.sh "$stage/$name/examples/"
  cp -R README.md README.en.md README.zh-CN.md QUICKSTART.md SECURITY.md CONTRIBUTING.md CANDIDATE.md packaging/compat/.mcp.json packaging/compat/.codex-plugin packaging/compat/.claude-plugin packaging/portable/*.json "$stage/$name/"
  COPYFILE_DISABLE=1 tar --no-xattrs -czf "$stage/$name.tar.gz" -C "$stage" "$name"
 done
done
(cd "$stage" && shasum -a 256 redispilot-*.tar.gz > "SHA256SUMS-$version" && shasum -a 256 -c "SHA256SUMS-$version")
# Rename complete files so readers cannot see a partially written archive.
mv "$stage"/*.tar.gz "$stage/SHA256SUMS-$version" dist/
