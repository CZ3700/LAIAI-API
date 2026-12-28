import unittest

from paired import summarize
from test_trial import observation


def pair(n=2):
    header = dict(
        format=1,
        worker="a" * 64,
        go="go1.26.10",
        os="darwin",
        arch="arm64",
        processors=2,
        rounds=n,
        events=500,
        budget_ns=10_000_000,
    )
    rows = [header]
    for i in range(1, n + 1):
        for width in [2, 4] if i % 2 else [4, 2]:
            rows.append([observation(j, i) for j in range(1, width + 1)])
    return rows


class PairedWorkloads(unittest.TestCase):
    def test_matched_and_extra_streams(self):
        rows = pair()
        report = summarize(rows, rounds=2)
        self.assertTrue(report["passed"])
        self.assertEqual(
            report["paired_streams"], {"both": 4, "only_two": 0, "only_four": 0, "neither": 0}
        )
        self.assertEqual(report["four_extra"]["events_delivered"], 2000)
        rows[1][0].update(verdict="open", delivered=0, event_ns=[])
        rows[2][0].update(verdict="timeout", delivered=1, event_ns=[1, 12_000_000])
        rows[2][2].update(verdict="mismatch", delivered=0, event_ns=[5])
        rows[3][1].update(verdict="transform", delivered=0, event_ns=[7])
        rows[4][0]["event_ns"][0] = 11_000_000
        report = summarize(rows, rounds=2)
        self.assertFalse(report["passed"])
        self.assertEqual(
            report["paired_streams"], {"both": 2, "only_two": 1, "only_four": 0, "neither": 1}
        )
        self.assertEqual(report["wall_over_budget"], {"two": 1, "four_primary": 1, "four_extra": 0})
        self.assertEqual(len(report["interruptions"]), 4)
        self.assertEqual(
            report["interruptions"][1],
            dict(round=1, width=4, lane=1, step=2, verdict="timeout", ns=12_000_000),
        )
        self.assertEqual(report["interruptions"][2]["lane"], 3)

    def test_missing_failure_and_different_inputs_rejected(self):
        for key, value in (
            ("worker", ""),
            ("events", 501),
            ("rounds", 3),
            ("processors", True),
            ("budget_ns", 11_000_000),
            ("extra", True),
        ):
            with self.subTest(key=key), self.assertRaises(ValueError):
                rows = pair()
                rows[0][key] = value
                summarize(rows, rounds=2)
        for alter in (
            lambda x: x.pop(),
            lambda x: x.append(x[1]),
            lambda x: x[2].pop(),
            lambda x: x[3].reverse(),
            lambda x: x[2][2].update(lane=2),
            lambda x: x[1][0].update(round=2),
            lambda x: x[4][1].update(event_ns=[1]),
            lambda x: x[3][3].update(round=True),
            lambda x: x[2][3].update(lane=4.0),
            lambda x: x.insert(3, x.pop()),
        ):
            with self.assertRaises(ValueError):
                rows = pair()
                alter(rows)
                summarize(rows, rounds=2)
