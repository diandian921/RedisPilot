#!/bin/sh
set -eu
# Disposable container only. Never mount a home, system keyring or database.
image=${RP_TEST_IMAGE:-local/claude-code-workspace:latest}
source_container=${RP_TEST_CLAUDE:-cc}
version=$(python3 -B .verify/release_version.py)
archive=dist/redispilot-$version-linux-amd64.tar.gz
test -s "$archive"
(
  COPYFILE_DISABLE=1 tar --no-xattrs -cf - -C dist "$(basename "$archive")" -C ../.verify shared_claude.cjs claude_matrix.cjs
  docker exec "$source_container" tar -C /home/claude/.npm-global/lib/node_modules/@anthropic-ai/claude-code/bin -cf - claude.exe
) | docker run --pull never --rm -i --user 0 --entrypoint sh "$image" -ec '
  export DEBIAN_FRONTEND=noninteractive
  if ! command -v gnome-keyring-daemon >/dev/null || ! command -v redis-server >/dev/null; then
    apt-get -o Acquire::Retries=1 -o Acquire::http::Timeout=12 update -qq
    apt-get install -yq --no-install-recommends dbus gnome-keyring redis-server > /tmp/apt-log
  fi
  cd "$(mktemp -d)"
  export HOME=$PWD XDG_RUNTIME_DIR=$PWD/run
  mkdir -m700 "$XDG_RUNTIME_DIR"
  tar -ixf -
  tar xzf redispilot-*-linux-amd64.tar.gz --strip-components=1
  redis-server --port 0 --save "" --appendonly no --unixsocket "$PWD/r.sock" --requirepass synthetic-linux --daemonize yes
  export REDISCLI_AUTH=synthetic-linux REDISPILOT_SECRET_DEMO=synthetic-linux
  redis-cli -s "$PWD/r.sock" -n 1 SET demo:shared T6-DB1 EX 600 >/dev/null
  ./redispilot add -name lab -address "$PWD/r.sock" -db 1 -prefix demo: -auth env -env REDISPILOT_SECRET_DEMO >/dev/null
  ./redispilot read -name lab -key demo:shared | grep -q T6-DB1
  if printf "%s\n" synthetic-linux | DBUS_SESSION_BUS_ADDRESS=unix:path=/tmp/no-bus ./redispilot add -name absent -address "$PWD/r.sock" -db 1 -prefix demo: -auth keychain 2>err; then exit 1; fi
  grep -q "credential unavailable" err
  echo "headless reference and unavailable vault OK"
  dbus-run-session -- sh -ec '\''
    printf "%s" ephemeral-unlock | gnome-keyring-daemon --unlock --components=secrets >/dev/null
    printf "%s\n" synthetic-linux | ./redispilot add -name managed -address "$PWD/r.sock" -db 1 -prefix demo: -auth keychain >record
    ./redispilot read -name managed -key demo:shared | grep -q T6-DB1
    revision=$(node -p "JSON.parse(require(\"fs\").readFileSync(\"record\")).revision")
    ./redispilot remove -name managed -revision "$revision" >/dev/null
    echo "Linux Secret Service store, retrieve and delete OK"
  '\''
  ! grep -a -q synthetic-linux .redispilot/redispilot.db
  ./redispilot setup -client claude -config config.json -no-skill -apply >/dev/null
  ./redispilot setup -client claude -config config.json -no-skill -apply | grep -q unchanged
  ./redispilot setup -client claude -config config.json -no-skill -remove -apply | grep -q "\"change\":\"remove\""
  ./redispilot setup -client claude -config config.json -no-skill -apply | grep -q "\"change\":\"add\""
  mkdir plugin
  cp -R .claude-plugin .mcp.json mcp.json plugin.json skills plugin/
  node shared_claude.cjs --pure --plugin
  node shared_claude.cjs --pure
  node claude_matrix.cjs
'
