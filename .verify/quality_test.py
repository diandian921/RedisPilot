"""Negative controls for RC quality gates. No Redis or build required."""
from pathlib import Path
import tempfile
import unittest

import quality as q
from macos import check_commands
from gate_index import discover


class GateTests(unittest.TestCase):
    def test_macos_deployment_target(self):
        valid = "Load command 8\n  cmd LC_BUILD_VERSION\n platform 1\n minos 15.0\n sdk 26.5\n"
        check_commands(valid)
        check_commands(valid.replace("platform 1", "platform MACOS"))
        for bad in ("", valid * 2, valid.replace("minos", "other"),
                    valid.replace("platform 1", "platform 2"),
                    valid.replace("15.0", "14.0"), valid.replace("15.0", "26.0"),
                    valid.replace("15.0", "15.0.1"), valid.replace("15.0", "15.0\n minos 26.0"),
                    valid.replace("LC_BUILD_VERSION", "LC_VERSION_MIN_MACOSX")):
            with self.subTest(output=bad), self.assertRaises(ValueError):
                check_commands(bad)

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
        block = q.MODULE+"core.go:1.1,1.2 1 1\n"
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "test.out"
            for contents in ("", "mode: count\n" + block, "mode: atomic\n" + block * 2,
                             "mode: atomic\n"+q.MODULE+"core.go:1.1,1.2 1 0\n"):
                path.write_text(contents)
                with self.assertRaises(ValueError):
                    q.read_profile(path)

    def test_build_specific_packages(self):
        stream = ('{"ImportPath":"m/a","GoFiles":["a.go","b.go"]}'
                  '{"ImportPath":"m/b","GoFiles":["b.go"],"TestGoFiles":["b_test.go"]}'
                  '{"ImportPath":"m/c","GoFiles":["c.go"],"XTestGoFiles":["c_test.go"]}')
        self.assertEqual(q.profile_layout(stream), ({"m/a/a.go", "m/a/b.go"}, 2))

    def test_two_test_packages(self):
        a = q.MODULE+"main.go"
        row = a + ":1.1,1.2 2 "
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "profile"
            for hits in ("12", "012"):
                path.write_text("mode: atomic\n" + "".join(row + h + "\n" for h in hits))
                zeros = {a} if len(hits) == 3 else set()
                data = q.read_profile(path, zero_profiles=zeros, suites=2)
                self.assertEqual(list(data.values()), [(2, 3)])
                self.assertEqual(q.score(data), (2, 2))
            for lines in ([row+"1"], [row+"1", row+"2", row+"0"],
                          [row+"0", row.replace(" 2 ", " 3 ")+"1"]):
                path.write_text("mode: atomic\n" + "\n".join(lines) + "\n")
                with self.assertRaises(ValueError):
                    q.read_profile(path, suites=2)

    def test_package_profiles(self):
        file=q.MODULE+"main.go"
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
                q.read_profile(path,zero_profiles={q.MODULE+"internal/app/core.go"})

    def test_missing_policy_cases(self):
        required = q.required_tests(False)
        self.assertTrue(any(t.endswith("/stale") for t in required))
        self.assertTrue(any(t.endswith("/vault") for t in required))
        q.verify_tests(required, False)
        for name in required:
            with self.assertRaises(ValueError):
                q.verify_tests(required - {name}, False)
        with self.assertRaises(ValueError):
            q.verify_tests(required, True)

    def test_gate_identity_survives_renames(self):
        marker = "// gate:test bounded-read\nfunc TestNewName(t *testing.T) {}"
        sample = ("internal/another/read_test.go", marker)
        self.assertEqual(discover([sample])[("test", "bounded-read")], (sample[0], "TestNewName"))
        with self.assertRaises(ValueError):
            discover([sample, sample])
        with self.assertRaises(ValueError):
            discover([(sample[0], marker.splitlines()[0])])

    def test_missing_functions(self):
        with self.assertRaises(ValueError):
            list(q.function_scores("", {}))


if __name__ == "__main__":
    unittest.main(verbosity=2)
