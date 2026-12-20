#!/bin/sh
# Compare two logical databases on a disposable, socket-only Redis instance.
set -eu
umask 077
unset REDISCLI_AUTH
cd "$(dirname "$0")/.."
rp=./bin/redispilot
if [ ! -x "$rp" ]; then rp=./redispilot; fi
if [ ! -x "$rp" ]; then
    echo 'Build first with go build -o bin/redispilot .' >&2
    exit 1
fi
for tool in redis-server redis-cli; do
    command -v "$tool" >/dev/null || { echo "Missing $tool" >&2; exit 1; }
done

lab=$(mktemp -d /tmp/rp-compare.XXXXXX)
sock="$lab/cache.sock"
pid=
cleanup() {
    if [ -n "$pid" ]; then
        kill "$pid" 2>/dev/null || true
        wait "$pid" 2>/dev/null || true
    fi
    rm -rf "$lab"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

redis-server --port 0 --dir "$lab" --save "" --appendonly no \
    --unixsocket "$sock" --unixsocketperm 700 >"$lab/server.log" 2>&1 &
pid=$!
tries=0
until [ -S "$sock" ] && [ "$(redis-cli -s "$sock" PING 2>/dev/null)" = PONG ]; do
    tries=$((tries + 1))
    if [ "$tries" -ge 100 ] || ! kill -0 "$pid" 2>/dev/null; then
        echo 'Temporary Redis did not start.' >&2
        exit 1
    fi
    sleep 0.05
done

# Only redis-cli seeds the isolated fixture. The two RedisPilot entries are read-only.
redis-cli -s "$sock" -n 0 HSET demo:profile tier silver region west >/dev/null
redis-cli -s "$sock" -n 1 HSET demo:profile tier silver region west >/dev/null
redis-cli -s "$sock" -n 1 EXPIRE demo:profile 300 >/dev/null

compare_db() {
    "$rp" -dir "$lab/state" add -name "$1" -address "$sock" -db "$2" \
        -prefix demo: -auth none -read-only >/dev/null
    printf '%s (DB %s)  ' "$1" "$2"
    "$rp" -dir "$lab/state" inspect -name "$1" -key demo:profile
}
compare_db blue 0
compare_db green 1
