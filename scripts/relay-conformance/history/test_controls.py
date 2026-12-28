from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import controls as c
from history import compare


class Controls(unittest.TestCase):
    def setUp(self):
        self.tests = {"pkg:"+name: "original.go" for name in c.CASES}

    def test_exact_selection_only(self):
        self.tests["pkg:TestExtra"] = "extra.go"
        subset = c.select(self.tests)
        self.assertEqual(len(subset), 24)
        self.assertNotIn("pkg:TestExtra", subset)

    def test_missing_or_duplicate_is_not_allowed(self):
        key = next(iter(self.tests))
        with self.assertRaises(RuntimeError):
            c.select({**self.tests, "also"+key: "extra.go"})
        del self.tests[key]
        with self.assertRaises(RuntimeError):
            c.select(self.tests)

    def test_fix_is_limited_to_test_files(self):
        names = c.touched()
        self.assertEqual(len(names), 22)
        self.assertTrue(all(n.endswith("_test.go") for n in names))

    def test_changed_fixtures_rejected_before_patch(self):
        with TemporaryDirectory() as work:
            target = Path(work) / "bad.diff"
            target.write_text("--- a/core/a.go\n+++ b/core/a.go\n")
            with patch.object(c, "DIFF", target), self.assertRaises(RuntimeError):
                c.touched()

    def test_controls_cannot_certify_original_behavior(self):
        def report(last):
            old = {key: dict(status="pass", children=set(), failures=[], skipped=[]) for key in self.tests}
            new = {k: dict(v) for k, v in old.items()}
            new[next(iter(new))]["status"] = last
            return c.label(compare(old, new, self.tests))

        good = report("pass")
        self.assertTrue(good["controls_passed"])
        self.assertNotIn("unchanged", good)
        self.assertEqual(set(row["scenario"] for row in good["rows"]), set(c.CASES.values()))
        for v in ("fail", "skip"):
            self.assertFalse(report(v)["controls_passed"])
