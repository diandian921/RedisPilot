"""Mac release check. Run with Python 3.11+ from the module root.

The deterministic commit-window cases are in TestConfigCommit. This probe
also verifies that the CLI takes the guarded path with a real second writer.
"""
import os
from pathlib import Path
import shutil
import subprocess as sp
import tempfile
import time
import tomllib

from recovery import BIN, unpack


def overlap(root, size):
    original = b'[mcp_servers.other]\ncommand="before"\n#' + b' ' * size
    edit = b'[mcp_servers.other]\ncommand="concurrent"\n'
    kept = recovered = 0
    for attempt in range(12):
        d = root / f"trial-{size}-{attempt}"
        d.mkdir()
        cfg, other = d / "config.toml", d / "edit"
        cfg.write_bytes(original)
        other.write_bytes(edit)
        args = [BIN, "-dir", d / "state", "setup", "-client", "codex",
                "-config", cfg, "-apply"]
        with sp.Popen(args, cwd=d, env={"HOME": str(d), "PATH": os.environ["PATH"]},
                      stdout=sp.PIPE, stderr=sp.PIPE) as proc:
            try:
                end = time.monotonic() + 10
                while proc.poll() is None and time.monotonic() < end:
                    if any(name.startswith(".redispilot-") for name in os.listdir(d)):
                        os.replace(other, cfg)
                        break
                    time.sleep(.0001)
                _, err = proc.communicate(timeout=10)
            finally:
                if proc.poll() is None:
                    proc.kill()
        if other.exists():
            assert proc.returncode == 0, "setup failed without an overlapping save"
            continue
        servers = tomllib.loads(cfg.read_text())["mcp_servers"]
        if servers["other"]["command"] == "concurrent":
            kept += 1
        else:
            assert proc.returncode != 0, "silent overwrite"
            backups = [f for f in d.glob(".redispilot-*")
                       if os.fsencode(f) in err and f.read_bytes() == edit]
            assert len(backups) == 1, "missing recovery copy"
            recovered += 1
        if kept + recovered == 4:
            break
    assert kept + recovered == 4, "insufficient overlap, retry on a local filesystem"
    print("padding", size, "in place", kept, "recoverable", recovered)


def legacy(root):
    binary = unpack("1.0.0-rc.1", root)
    for client, start in [("claude", b"{}"), ("codex", b"# ")]:
        cfg = root / client
        raw = start + b" " * (4194294 - len(start))
        cfg.write_bytes(raw)
        args = ["-dir", root / "state", "setup", "-client", client, "-config", cfg, "-apply"]
        env = {"HOME": str(root), "PATH": os.environ["PATH"]}

        def run(exe, *flags):
            sp.run([exe, *args, *flags], env=env, cwd=root, timeout=12,
                   stdout=sp.DEVNULL, check=True)

        run(BIN, "-remove")
        assert cfg.read_bytes() == raw
        old = root / ("old-" + client)
        shutil.copy2(binary, old)
        run(old)
        assert cfg.stat().st_size > 4 << 20
        shutil.copyfile(BIN, old)
        run(old, "-remove")
        assert cfg.read_bytes() == raw + (b"\n" if client == "codex" else b"")
        print(client, "near-limit no-op and RC1 same-path recovery OK")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(dir="/tmp", prefix="rp-save-") as tmp:
        root = Path(tmp)
        for padding in (0, 2_000_000):
            overlap(root, padding)
        legacy(root)
