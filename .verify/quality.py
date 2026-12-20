"""Mac quality gate. No packaged binary or user state is overwritten."""
import csv
import json
import os
from pathlib import Path
import re
import subprocess as sp
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
VERIFY = ROOT / ".verify"
CORE = ("config.go", "core.go", "pools.go", "keychain_darwin.go", "permissions_unix.go",
        "http.go", "server.go", "mutation.go", "skill.go")
FUNCTIONS = {
    "skill.go": ("registerSkill", "installSkill"),
    "mutation.go": ("allows", "mode", "changeAccess", "checkCurrent", "mutate", "applyMutation"),
    "core.go": ("rotate", "cleanup", "create", "activate", "remove"),
    "pools.go": ("readSecret", "client"),
    "server.go": ("issue", "consume"),
    "store.go": ("insert", "revise", "drop"),
    "http.go": ("restrict",),
}
CORE+=("compare.go",)
CORE=tuple("internal/app/"+f for f in CORE)+("internal/policy/scope.go","internal/mcp/limit.go","internal/transport/guard.go","internal/credentials/expiry.go")
FUNCTIONS={"internal/app/"+f:v for f,v in FUNCTIONS.items()}
# A coverage hit alone says nothing about what the test asserted.
POLICIES = {
    "rc8": "TestCollections TestCompareAndRedact TestBatchAccess TestCollectionBoundaries TestBatchQuota",
    "rc7": "TestFieldAndStrict TestSparseScan TestDoctor TestAuditOutcome",
    "rc6": "TestReaderScope TestAdmission TestStateless20260728 TestBundleProtection",
    "skill": "TestSkillDiscovery TestSkillInstall TestSkillCacheEvidence TestSkillInvalidInput",
    "access": "TestGrantBoundaries TestPolicyBoundaries TestOnceAndPermanent TestMutationSerialization TestCLIProtectedFlow",
    "approval": "TestApprovalCapacity TestChallengeBinding TestHTTPDistinctApprovals",
    "dispatch": "TestFinalWriteCheck TestWatchedWriteConflict TestMutationWriterBusy TestUnknownOutcomeNotReplayed TestHTTPLostMutationResponse",
    "ACL": "TestReadACL TestReadDenials TestRedisACL",
    "scope": "TestPolicy TestReadLimits TestCLIInputs TestReadEncodingAndLimits TestPortableImport TestStdioRouting",
    "credentials": "TestCredentials TestCredentialPolicy TestRotationFailures TestPoolFailures TestConcurrentPoolPublication TestShutdownDuringLookup TestRevisionDuringCredentialLookup",
    "identity": "TestLocalHandshake TestLocalOwnership TestUnverifiedLocalEndpoint TestHTTPPolicyMatrix TestHTTPAccessAndSessions TestHTTPAccountsAndDB",
    "registry": "TestStorageBoundaries TestRegistryFailures TestLegacyUpgrade TestConfigCommit TestPortableInputBoundaries",
}
CASES = {
    "TestGrantBoundaries": "missing stale noManager noInteraction noForm differentID unknownAccess writeCeiling deleteCeiling decline",
    "TestRotationFailures": "missing stale empty probe vault",
    "TestReadDenials": "scan type pttl strlen hstrlen hget hscan",
    "TestStorageBoundaries": "notDir public mode symlink corrupt future partial",
    "TestConfigCommit": "before during created locked",
}
EXTERNAL = ("setup_smoke", "auto_smoke", "codex_matrix")


def require(ok, message):
    if not ok:
        raise ValueError(message)


def read_profile(path, *, zero_profiles=(), suites=1):
    lines = path.read_text().splitlines()
    require(lines and lines[0] == "mode: atomic", f"{path}: expected atomic counters")
    require(suites > 0, "no test binaries")
    blocks, copies = {}, {}
    has_zero = set()
    for line in lines[1:]:
        position, count, hits = line.split()
        require(re.fullmatch(r"redispilot/(?:\w+/)*[\w.]+\.go:\d+\.\d+,\d+\.\d+", position)
                and count.isdecimal() and hits.isdecimal(), f"{path}: invalid block {position}")
        n, old = blocks.get(position, (int(count), 0))
        require(n == int(count), f"{path}: conflicting statement count at {position}")
        blocks[position] = n, old + int(hits)
        copies[position] = copies.get(position, 0) + 1
        if int(hits) == 0:
            has_zero.add(position)
    # Each test binary contributes one full -coverpkg=./... profile.
    # No-test packages contribute one extra all-zero copy of their own blocks.
    seen = set()
    for pos, count in copies.items():
        name = pos.split(":")[0]
        extra = name in zero_profiles
        require(count == suites + int(extra), f"{path}: wrong block multiplicity at {pos}")
        if extra:
            require(pos in has_zero, f"{path}: missing zero counter at {pos}")
            seen.add(name)
    require(seen == set(zero_profiles), "incomplete extra Go zero profile")
    require(any(n and hits for n, hits in blocks.values()), f"{path}: no covered statements")
    return blocks


def merge(base, other):
    require(base.keys() == other.keys(), "coverage block sets differ")
    result = {}
    for pos, (n, hits) in base.items():
        m, more = other[pos]
        require(m == n, f"statement count mismatch at {pos}")
        result[pos] = n, hits + more
    return result


def score(blocks):
    return sum(n for n, hits in blocks.values() if hits), sum(n for n, _ in blocks.values())


def threshold(label, covered, total, minimum):
    # Compare integers, never the rounded percentage printed by go test.
    require(total > 0 and covered * 100 >= minimum * total,
            f"{label}: {covered}/{total} below {minimum}%")


def required_tests(tagged):
    needed = set(" ".join(POLICIES.values()).split())
    for parent, cases in CASES.items():
        needed.update(parent + "/" + case for case in cases.split())
    if tagged:
        needed.update(("TestTemporaryKeychain", "TestKeychainInputLimits"))
    return needed


def verify_tests(passed, tagged):
    needed = required_tests(tagged)
    require(not needed - passed, "required tests missing: " + ", ".join(sorted(needed - passed)))


def go_suite(out, name, tagged):
    profile = out / (name + ".out")
    cmd = ["go", "test", "-json", "-race", "-count=1", "-timeout=210s",
           "-coverpkg=./...", "-covermode=atomic", "-coverprofile=" + str(profile)]
    if tagged:
        cmd.append("-tags=keychaintest")
    proc = sp.run(cmd + ["./..."], cwd=ROOT, stdout=sp.PIPE, text=True)
    passed = set()
    skipped = set()
    for line in proc.stdout.splitlines():
        event = json.loads(line)
        test = event.get("Test")
        if proc.returncode and "Output" in event:
            print(event["Output"], end="", file=sys.stderr)
        if test and event["Action"] in ("pass", "skip"):
            (passed if event["Action"] == "pass" else skipped).add(test)
    proc.check_returncode()
    require(not skipped, "skipped tests: " + ", ".join(sorted(skipped)))
    verify_tests(passed, tagged)
    (out / (name + ".tests")).write_text("\n".join(sorted(passed)) + "\n")
    print(name, sum("/" not in t for t in passed), "top-level tests passed", flush=True)
    # Match the suite's build tags. Files with only types/constants have
    # no blocks. Full block parity is also checked against the instrumented binary.
    return test_profile(profile, tagged)


def test_profile(profile, tagged):
    packages = sp.check_output(["go", "list", "-race", "-json"] +
                               (["-tags=keychaintest"] if tagged else []) + ["./..."],
                               cwd=ROOT, text=True)
    candidates, suites = profile_layout(packages)
    covered_files = {line.split(":", 1)[0] for line in profile.read_text().splitlines()[1:]}
    return read_profile(profile, zero_profiles=candidates & covered_files, suites=suites)


def profile_layout(packages):
    result, suites = set(), 0
    decoder = json.JSONDecoder()
    while packages.strip():
        packages = packages.lstrip()
        pkg, end = decoder.raw_decode(packages)
        packages = packages[end:]
        if pkg.get("TestGoFiles") or pkg.get("XTestGoFiles"):
            suites += 1
        else:
            for key in ("GoFiles", "CgoFiles"):
                result.update(pkg["ImportPath"] + "/" + name for name in pkg.get(key, []))
    return result, suites


def instrumented(out):
    # Each suite gets fresh counters. A stale/empty directory cannot satisfy it.
    with tempfile.TemporaryDirectory(prefix="rp-cover-") as temp:
        lab = Path(temp)
        (lab / "bin").mkdir()
        sp.run(["go", "build", "-cover", "-coverpkg=./...", "-covermode=atomic", "-tags=keychaintest",
                "-o", lab / "bin/redispilot", "."], cwd=ROOT, check=True)
        for name in EXTERNAL:
            directory = lab / name
            directory.mkdir()
            env = dict(os.environ, GOCOVERDIR=str(directory))
            script = VERIFY / (name + ".py")
            sp.run([sys.executable, "-B", script], cwd=lab, env=env, check=True, timeout=180)
            profile = out / (name + ".out")
            sp.run(["go", "tool", "covdata", "textfmt", "-i=" + str(directory),
                    "-o=" + str(profile)], cwd=ROOT, check=True)
            yield read_profile(profile)


def by_file(blocks, filename):
    return {pos: v for pos, v in blocks.items() if pos.startswith("redispilot/" + filename + ":")}


def function_scores(report, blocks):
    # Go supplies declaration lines. Compute exact statement fractions between
    # declarations, including closures, without parsing rounded percentages.
    starts = {}
    for line in report.splitlines():
        m = re.match(r"redispilot/([\w/]+\.go):(\d+):\s+(\w+)\s+", line)
        if m:
            starts.setdefault(m[1], []).append((int(m[2]), m[3]))
    for filename, required in FUNCTIONS.items():
        decls = sorted(starts.get(filename, []))
        rows = by_file(blocks, filename)
        for name in required:
            indices = [i for i, (_, fn) in enumerate(decls) if fn == name]
            require(len(indices) == 1, f"missing or ambiguous {filename}/{name}")
            i = indices[0]
            lo = decls[i][0]
            hi = decls[i + 1][0] if i + 1 < len(decls) else sys.maxsize
            selected = {p: v for p, v in rows.items() if lo <= int(p.split(":")[1].split(".")[0]) < hi}
            yield filename + "/" + name, score(selected)


def gates(out, default, keyed, combined):
    path = out / "merged.out"
    with path.open("w") as f:
        print("mode: atomic", file=f)
        for pos, (n, hits) in combined.items():
            print(pos, n, hits, file=f)
    report = sp.check_output(["go", "tool", "cover", "-func=" + str(path)], cwd=ROOT, text=True)
    (out / "functions.txt").write_text(report)
    sp.run(["go", "tool", "cover", "-html=" + str(path), "-o", out / "coverage.html"], cwd=ROOT, check=True)
    rows = [("default", *score(default), 85), ("keychaintest", *score(keyed), 85),
            ("merged", *score(combined), 90)]
    files = {pos.split("/",1)[1].split(":")[0] for pos in combined}
    require(set(CORE) <= files, "missing mandatory source file")
    for filename in sorted(files):
        rows.append((filename, *score(by_file(combined, filename)), 95 if filename in CORE else 0))
    for name, counts in function_scores(report, combined):
        rows.append((name, *counts, 95))
    failures = []
    with (out / "metrics.csv").open("w", newline="") as f:
        writer = csv.writer(f)
        writer.writerow(("scope", "covered", "total", "percent", "minimum"))
        for name, covered, total, minimum in rows:
            pct = f"{100*covered/total:.2f}" if total else "N/A"
            writer.writerow((name, covered, total, pct, minimum or ""))
            if minimum:
                print(name, f"{covered}/{total}", pct + "%", "minimum", str(minimum) + "%")
                try:
                    threshold(name, covered, total, minimum)
                except ValueError as e:
                    failures.append(str(e))
    require(not failures, "\n".join(failures))


def main():
    require(sys.platform == "darwin" and __debug__, "run on the release Mac with Python assertions enabled")
    out = Path(sys.argv[1]).resolve()
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    default = go_suite(out, "default", False)
    keyed = go_suite(out, "keychaintest", True)
    # Both Go profiles describe the same production code. Do not add default
    # coverage to the tagged baseline used for the RC3 comparison.
    merge(default, keyed)
    combined = keyed
    for extra in instrumented(out):
        combined = merge(combined, extra)
    gates(out, default, keyed, combined)
    (out / "PASS").write_text("All required tests and thresholds passed.\n")


if __name__ == "__main__":
    main()
