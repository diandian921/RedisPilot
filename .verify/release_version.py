"""Derive the version from the server and verify the shipped manifests."""
import json
from pathlib import Path
import re

ROOT = Path(__file__).resolve().parents[1]
VERSION = re.search(r'^const version = "(\d+\.\d+\.\d+(?:-rc\.\d+)?)"$',
                    (ROOT / 'internal/app/local.go').read_text(), re.M)[1]

if __name__ == "__main__":
    for filename in ("compat/.codex-plugin/plugin.json", "compat/.claude-plugin/plugin.json",
                     "portable/plugin.json"):
        if json.loads((ROOT / 'packaging' / filename).read_text())["version"] != VERSION:
            raise SystemExit(f"version mismatch in {filename}")
    print(VERSION)
