"""Reject new unpinned external workflow steps in either workflow."""
from pathlib import Path
import re
import unittest

ROOT = Path(__file__).resolve().parents[1]
USES = re.compile(r"^\s*(?:-\s*)?uses\s*:\s*['\"]?([^'\"\s#]+)", re.M)
PIN = re.compile(r'[\w./-]+@[0-9a-f]{40}')


def validate(text):
    actions = USES.findall(text)
    assert actions
    for action in actions:
        assert action.startswith("./") or PIN.fullmatch(action), action


class WorkflowTests(unittest.TestCase):
    def test_commit_pins(self):
        for path in (ROOT / ".github/workflows").glob("*.y*ml"):
            validate(path.read_text())
        validate("  - uses: ./local\n  - uses: actions/test@" + "a" * 40)
        for value in ["v4", "main", "ab123", "1" * 41, "z" * 40]:
            with self.assertRaises(AssertionError):
                validate(f"  - uses: 'actions/checkout@{value}' # test")


if __name__ == "__main__":
    unittest.main()
