"""Negative controls for RC quality gates. No Redis or build required."""
from pathlib import Path
import tempfile
import unittest

import quality as q


class GateTests(unittest.TestCase):
    def test_thresholds_are_unrounded(self):
        for minimum in (85, 90, 95):
            with self.subTest(minimum=minimum):
                q.threshold("at threshold", minimum, 100, minimum)
                with self.assertRaises(ValueError):
                    q.threshold("rounds up", minimum * 1000 - 1, 100000, minimum)
                with self.assertRaises(ValueError):
                    q.threshold("absent", 0, 0, minimum)

    def test_merge_rejects_different_code(self):
        base = {"a": (2, 3), "b": (1, 0)}
        for extra in ({"a": (2, 1)}, {"a": (3, 1), "b": (1, 1)}):
            with self.assertRaises(ValueError):
                q.merge(base, extra)
        self.assertEqual(q.score(q.merge(base, base)), (2, 3))
        self.assertEqual(q.score(q.merge(base, {"a": (2, 1), "b": (1, 1)})), (3, 3))

    def test_missing_or_malformed_evidence(self):
        block = "redispilot/core.go:1.1,1.2 1 1\n"
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "test.out"
            for contents in ("", "mode: count\n" + block, "mode: atomic\n" + block * 2,
                             "mode: atomic\nredispilot/core.go:1.1,1.2 1 0\n"):
                path.write_text(contents)
                with self.assertRaises(ValueError):
                    q.read_profile(path)

    def test_package_profiles(self):
        file="redispilot/main.go"
        line=file+":1.1,1.2 1 "
        with tempfile.TemporaryDirectory() as tmp:
            path=Path(tmp)/"profile"
            for counts in ("1","11","010","00"):
                path.write_text("mode: atomic\n"+"".join(line+c+"\n" for c in counts))
                with self.assertRaises(ValueError):
                    q.read_profile(path, zero_profiles={file})
            path.write_text("mode: atomic\n"+line+"0\n"+line+"1\n")
            self.assertEqual(q.score(q.read_profile(path,zero_profiles={file})),(1,1))
            with self.assertRaises(ValueError):
                q.read_profile(path,zero_profiles={"redispilot/internal/app/core.go"})

    def test_missing_policy_cases(self):
        required = q.required_tests(False)
        self.assertIn("TestGrantBoundaries/stale", required)
        self.assertIn("TestRotationFailures/vault", required)
        q.verify_tests(required, False)
        for name in required:
            with self.assertRaises(ValueError):
                q.verify_tests(required - {name}, False)
        with self.assertRaises(ValueError):
            q.verify_tests(required, True)

    def test_missing_functions(self):
        with self.assertRaises(ValueError):
            list(q.function_scores("", {}))


if __name__ == "__main__":
    unittest.main(verbosity=2)
