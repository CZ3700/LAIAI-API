import unittest
import json
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

import gate
from gate import report


class Results(unittest.TestCase):
    def test_workspace_diagnoses_package_failure_without_a_failing_test(self):
        pkg = gate.MODULE + "server"
        events = [
            dict(Package=pkg, Action="start"),
            dict(Package=pkg, Action="run", Test="TestP01"),
            dict(Package=pkg, Action="pass", Test="TestP01"),
            dict(Package=pkg, Action="output", Output="Authorization: Bearer hidden-value\n"),
            dict(Package=pkg, Action="output", Output="WARNING: DATA RACE\n"),
            dict(Package=pkg, Action="output", Output="  /Users/private/repo/core/internal/server/call.go:54 +0x15\n"),
            dict(Package=pkg, Action="output", Output="testing: race detected outside of test execution\n"),
            dict(Package=pkg, Action="fail"),
        ]
        info = gate.TestEvents()
        result = report([("P01", "server", "TestP01")], info.read(events))
        self.assertFalse(result["passed"])
        self.assertEqual(result["cases"][0]["state"], "package-incomplete")
        summary = info.summary()
        self.assertEqual(summary["packages_without_failed_test"], [pkg])
        self.assertEqual(summary["counts"]["top"], {"run": 1, "pass": 1})
        self.assertEqual(summary["signals"][pkg], ["data-race", "race-outside-test"])
        self.assertEqual(summary["race_frames"][pkg], ["core/internal/server/call.go:54"])
        for text in ["hidden-value", "Authorization", "private", "0x15"]:
            self.assertNotIn(text, json.dumps(summary))

    def test_failure_location_without_subtest_label_or_log(self):
        pkg, name = gate.MODULE + "server", "TestM01Admission"
        info = gate.TestEvents()
        def e(action, suffix="", **fields):
            return dict(Package=pkg, Test=name+suffix, Action=action, **fields)
        list(info.read([
            e("run"), e("run", "/ok"), e("pass", "/ok"),
            e("run", "/private-label/one"),
            e("output", "/private-label/one", Output="   media_m01_test.go:161: private-answer"),
            e("output", "/private-label/one", Output="   private_label_test.go:10: message"),
            e("fail", "/private-label/one"), e("fail"),
        ]))
        out = info.summary()
        self.assertEqual(out["failures"], [
            dict(package=pkg, test=name, child=2, sites=["media_m01_test.go:161"]),
            dict(package=pkg, test=name, child=0, sites=[]),
        ])
        self.assertNotIn("private", json.dumps(out))

    def test_workspace_distinguishes_skips_children_and_failures(self):
        pkg = gate.MODULE + "server"
        info = gate.TestEvents()
        events = [
            dict(Package=pkg, Test="TestSample", Action="skip"),
            dict(Package=pkg, Test="TestOther/private_payload", Action="fail"),
            dict(Package=pkg, Test="TestOther", Action="fail"),
            dict(Package=pkg, Action="fail"),
            dict(Package="not-a-repo/private_payload", Action="output", Output="panic: private_payload\n"),
        ]
        list(info.read(events))
        summary = info.summary()
        self.assertEqual(summary["packages_without_failed_test"], [])
        self.assertEqual(summary["counts"]["top"], {"skip": 1, "fail": 1})
        self.assertEqual(summary["counts"]["child"], {"fail": 1})
        self.assertNotIn("private_payload", json.dumps(summary))

    def test_workspace_and_selected_have_different_scope(self):
        cases = [("P01", "server", "TestP01Example")]
        flags = gate.test_command(cases, race=True, workspace=True)
        for word in ["-race", "-count=1", "-json", "-timeout=85m", "./core/...", "./relay/..."]:
            self.assertIn(word, flags)
        self.assertNotIn("-run", flags)
        normal = gate.test_command(cases, race=False, workspace=False)
        self.assertIn("^(TestP01Example)$", normal)
        self.assertIn("./core/internal/server", normal)
        self.assertNotIn("-race", normal)
        self.assertNotIn("./core/...", normal)

    def evaluate(self, actions):
        events = ({"Package": "github.com/laiai/laiai-next/core/internal/server",
                   "Test": name, "Action": action} for name, action in actions)
        return report([("P01", "server", "TestP01")], events)["passed"]

    def test_require_run_and_completion(self):
        good = [("TestP01", "run"), ("TestP01", "pass"), ("", "pass")]
        self.assertTrue(self.evaluate(good))
        for sequence in ([], good[1:], good[:-1], good + [("", "fail")],
                         [("TestDifferent", "pass"), ("", "pass")],
                         good + [("TestP01", "pass")]):
            self.assertFalse(self.evaluate(sequence))

    def test_stop_at_first_terminal_event(self):
        for seq in ([("TestP01", "pass"), ("TestP01", "run"), ("", "pass")],
                    [("TestP01", "run"), ("", "pass"), ("TestP01", "pass")],
                    [("TestP01", "run"), ("TestP01", "pass"), ("TestP01/case", "run"),
                     ("TestP01/case", "pass"), ("", "pass")]):
            self.assertFalse(self.evaluate(seq))

    def test_inventory_rejects_same_size_substitutions(self):
        original = (gate.HERE / "cases.tsv").read_text()
        with TemporaryDirectory() as work, patch.object(gate, "HERE", Path(work)):
            f = Path(work) / "cases.tsv"
            f.write_text(original)
            self.assertEqual(len(gate.inventory()), 113)
            for test in ("TestLongStreamMaxDurationCutoff", "TestP01CapabilityIntersection"):
                f.write_text(original.replace(test, test + "Replacement"))
                with self.assertRaises(ValueError):
                    gate.inventory()

    def test_child_cannot_skip(self):
        head = [("TestP01", "run"), ("TestP01/sub", "run")]
        tail = [("TestP01", "pass"), ("", "pass")]
        for action in ("skip", "fail"):
            self.assertFalse(self.evaluate(head + [("TestP01/sub", action)] + tail))
        self.assertFalse(self.evaluate(head + tail))
        self.assertTrue(self.evaluate(head + [("TestP01/sub", "pass")] + tail))


if __name__ == "__main__":
    unittest.main()
