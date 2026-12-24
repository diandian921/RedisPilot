"""Build packaged Darwin executables and verify their actual deployment target."""
import os
import re
import subprocess
import sys

TARGET = "15.0"


def check_commands(output):
    # Inspect the deployment target, not the SDK used by the build machine.
    commands = re.split(r"(?m)^Load command \d+\s*$", output)
    versions = [cmd for cmd in commands if re.search(
        r"(?m)^\s*cmd\s+LC_(?:BUILD_VERSION|VERSION_MIN_\w+)\s*$", cmd)]
    if len(versions) != 1:
        raise ValueError("expected exactly one Mach-O deployment target")
    fields = [line.split() for line in versions[0].splitlines()]
    for key, allowed in (("cmd", {"LC_BUILD_VERSION"}),
                         ("platform", {"1", "MACOS"}),
                         ("minos", {TARGET, TARGET + ".0"})):
        values = [row[1:] for row in fields if row and row[0] == key]
        if len(values) != 1 or len(values[0]) != 1 or values[0][0] not in allowed:
            raise ValueError(f"expected macOS {TARGET}, unexpected {key} {values}")


def verify(binary):
    output = subprocess.check_output(["otool", "-l", binary], text=True)
    check_commands(output)


def build(arch, binary):
    flags = f"-O2 -g -mmacosx-version-min={TARGET}"
    env = dict(os.environ, GOOS="darwin", GOARCH=arch, CGO_ENABLED="1",
               MACOSX_DEPLOYMENT_TARGET=TARGET, CGO_CFLAGS=flags, CGO_LDFLAGS=flags)
    subprocess.run(["go", "build", "-trimpath", "-o", binary, "."], env=env, check=True)
    verify(binary)
    print(f"darwin/{arch} deployment target {TARGET} OK")


if __name__ == "__main__":
    build(*sys.argv[1:])
