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
    # Only synthetic secrets and a Redis bound to this disposable container.
    ip=$(hostname -i | cut -d " " -f 1)
    redis-server --bind "$ip" --port 16379 --save "" --appendonly no --requirepass synthetic-linux --daemonize yes
    redis-cli -h "$ip" -p 16379 -n 1 SET demo:direct fixture >/dev/null
    redis-cli -h "$ip" -p 16379 -n 1 SET other:key ignored >/dev/null
    redis-server --port 0 --save "" --appendonly no --unixsocket "$PWD/old.sock" --daemonize yes
    ./redispilot add -name moves -address "$PWD/old.sock" -auth none -read-only -db 1 -prefix demo: >old
    rev() { node -p "JSON.parse(require(\"fs\").readFileSync(process.argv[1])).revision" "$1"; }
    migrate() { ./redispilot migrate -name moves -revision "$(rev old)" -address "$ip:16379" -allow-private-plaintext "$@"; }
    migrate </dev/null | grep -q "\"preview\":true"
    if printf "%s\n" wrong | migrate -apply >out 2>err; then exit 1; fi
    grep -q "authentication failed" err
    ./redispilot test -name moves | grep -q "$(rev old)"
    printf "%s\n" synthetic-linux | migrate -apply >current
    ./redispilot doctor -name moves | grep -q "\"private_plaintext\":true"
    ./redispilot scan -name moves -prefix demo: -strict >scan
    grep -q "demo:direct" scan
    if grep -q other:key scan; then exit 1; fi
    revision=$(rev current)
    if printf "%s\n" wrong | ./redispilot rotate -name moves -revision "$revision" >out 2>err; then exit 1; fi
    grep -q "authentication failed" err
    ./redispilot read -name moves -key demo:direct | grep -q fixture
    printf "%s\n" synthetic-linux | ./redispilot add -name direct -address "$ip:16379" -read-only -db 1 -prefix demo: -allow-private-plaintext -auth keychain >added
    ./redispilot remove -name direct -revision "$(rev added)" >/dev/null
    redis-cli -h "$ip" -p 16379 CONFIG SET requirepass synthetic-rotated | grep -q OK
    printf "%s\n" synthetic-rotated | ./redispilot rotate -name moves -revision "$revision" >rotated
    test "$(rev rotated)" != "$revision"
    ./redispilot read -name moves -key demo:direct | grep -q fixture
    ./redispilot remove -name moves -revision "$(rev rotated)" >/dev/null
    if grep -aqE "synthetic-(linux|rotated)" .redispilot/redispilot.db current rotated added err; then exit 1; fi
    echo "PASS private socket migration, scoped scan and keyring rotation"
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
