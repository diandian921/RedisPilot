#!/bin/sh
# Release Mac only. Run from module root. No publishing or global install.
set -eu
test "$(go env GOOS)" = darwin
test "$(go env GOARCH)" = amd64
test -f .verify/quality.py
python=${PYTHON:-python3.12}
scanner=${GOVULNCHECK:-govulncheck}
static=${STATICCHECK:-staticcheck}
command -v "$static" >/dev/null
command -v "$scanner" >/dev/null
"$python" -c 'import sys; sys.exit(0 if sys.version_info >= (3,11) and __debug__ else 1)'
export PYTHONDONTWRITEBYTECODE=1
unset GOCOVERDIR RP_TEST_MAC_ONLY RP_TEST_SETUP
mkdir -p dist
lock=dist/.accept-lock
mkdir "$lock" || { echo "Another acceptance run owns $lock" >&2; exit 1; }
linux_pid=
cleanup() {
    if [ -n "$linux_pid" ]; then wait "$linux_pid" || true; fi
    rmdir "$lock"
}
trap cleanup EXIT
out=$(mktemp -d dist/acceptance.XXXXXXXX)
echo "Reports $out"
check() {
    label=$1
    shift
    echo "Running $label"
    if "$@" >"$out/$label.log" 2>&1; then
        echo "PASS $label"
    else
        echo "FAIL $label" >&2
        tail -n 30 "$out/$label.log" >&2
        exit 1
    fi
}
check gates "$python" .verify/quality_test.py
check semantics "$python" tests/answers_test.py
check skill-events "$python" tests/skill_events_test.py
check readers "$python" tests/readers_test.py
check deployment "$python" tests/deploy_test.py
check workflow-pins "$python" tests/workflow_test.py
check modules go mod verify
gofmt -l main.go cmd internal skills/embed.go > "$out/format.log"
test ! -s "$out/format.log" || { cat "$out/format.log"; exit 1; }
check staticcheck "$static" ./...
check install-entry sh .verify/install_entry.sh
check vet go vet ./...
check vet-keychain go vet -tags keychaintest ./...
check vet-windows env GOOS=windows CGO_ENABLED=0 go vet ./...
check windows-test-build env GOOS=windows CGO_ENABLED=0 go test -tags keychaintest -c -o "$out/windows.test.exe" ./internal/app
check package sh .verify/package.sh
check audit "$python" .verify/audit_candidate.py
check bundle "$python" tests/bundle_test.py
# Linux uses only its own disposable container and the completed archive.
# Collect its exit status even if the Mac checks fail.
sh .verify/linux_smoke.sh > "$out/linux.log" 2>&1 &
linux_pid=$!

check quality "$python" -u .verify/quality.py "$out/coverage"
test -f "$out/coverage/PASS"
for suite in setup_smoke setup_overlap quickstart auto_smoke recovery upgrade codex_matrix codex_smoke shared_smoke brew_smoke; do
    check "$suite" "$python" ".verify/$suite.py"
done
check pure env RP_TEST_SETUP=1 "$python" .verify/codex_smoke.py
check scanner "$scanner" -version
for os in darwin linux windows; do
    for arch in amd64 arm64; do
        check "scan-$os-$arch" env GOOS="$os" GOARCH="$arch" "$scanner" ./...
    done
done
if ! wait "$linux_pid"; then
    tail -n 30 "$out/linux.log" >&2
    exit 1
fi
linux_pid=
for mode in serve auto http; do
    grep -Fq "Claude $mode revoked current revision, read OK, delete denied, value intact" "$out/linux.log"
done
grep -Fq "PASS Claude plugin discovery" "$out/linux.log"
grep -Fq "PASS private socket migration, scoped scan and keyring rotation" "$out/linux.log"
echo "PASS linux"
check final-audit "$python" .verify/audit_candidate.py
echo 'All release checks passed.' > "$out/PASS"
echo "PASS $out"
