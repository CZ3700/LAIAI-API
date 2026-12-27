import unittest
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

    def test_child_cannot_skip(self):
        head = [("TestP01", "run"), ("TestP01/sub", "run")]
        tail = [("TestP01", "pass"), ("", "pass")]
        for action in ("skip", "fail"):
            self.assertFalse(self.evaluate(head + [("TestP01/sub", action)] + tail))
        self.assertFalse(self.evaluate(head + tail))
        self.assertTrue(self.evaluate(head + [("TestP01/sub", "pass")] + tail))


if __name__ == "__main__":
    unittest.main()
