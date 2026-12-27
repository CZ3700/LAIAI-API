import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

import gate
from gate import report


class Results(unittest.TestCase):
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
