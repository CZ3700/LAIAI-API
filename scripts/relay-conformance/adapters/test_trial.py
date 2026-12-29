import unittest

import trial


def observation(lane, round_id=1):
    return dict(round=round_id, lane=lane, verdict="ok", open_ns=2, event_ns=[1] * 500, delivered=500)


class StreamReference(unittest.TestCase):
    def test_summary(self):
        view = trial.summarize([observation(1), observation(2)], rounds=1)
        self.assertTrue(view["passed"])
        self.assertEqual(view["events_delivered"], 1000)
        self.assertEqual(view["elapsed_ns"]["p99"], 1)

    def test_short_streams(self):
        a = dict(observation(1), verdict="open", event_ns=[], delivered=0)
        b = dict(observation(2), verdict="timeout", event_ns=[10000001], delivered=0)
        view = trial.summarize([a, b], rounds=1)
        self.assertFalse(view["passed"])
        self.assertEqual(view["both_interrupted"], 1)
        self.assertEqual(view["events_attempted"], 1)
        self.assertEqual(view["events_delivered"], 0)
        self.assertEqual(view["elapsed_ns"]["max"], 10000001)

    def test_reject_invalid(self):
        for change in (dict(event_ns=[]), dict(open_ns=True), dict(lane=1), dict(round=3),
                       dict(delivered=499), dict(event_ns=[False] * 500), dict(verdict="timeout"),
                       dict(body="private"), dict(verdict="unknown")):
            with self.assertRaises(ValueError):
                trial.summarize([observation(1), dict(observation(2), **change)], rounds=1)
        with self.assertRaises(ValueError):
            trial.summarize([observation(1)], rounds=1)
        with self.assertRaises(ValueError):
            trial.summarize([observation(1), observation(2), observation(1, 2)], rounds=1)
        with self.assertRaises(ValueError):
            trial.decode('{"round":4,"round":1}')


if __name__ == "__main__":
    unittest.main()
