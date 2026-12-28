import unittest

from capacity import N
from pressure_burst import summarize_burst


def examples():
    return [
        dict(mode="limited", reserve=enabled, open_limit=4, width=n, hold_ms=ms,
             observed_ms=ms, state="53300" if ms else "", blocked=12 if ms else 0,
             used=2 if enabled and ms else 0, busy=0, sends=n, delivered=n, distinct=n,
             holds=n, active=0, captured=n, journal=n, logs=n, attempts=n,
             dropped=0, attempt_drops=0, paid=True, total=True, day=True, week=True, month=True,
             matched=n, elapsed_us=1000, trial=trial)
        for n in (4, 8, 16) for ms in (0, 2200) for enabled in (False, True)
        for trial in range(1, N + 1)
    ]


class Burst(unittest.TestCase):
    def test_no_averaging_of_holds_periods_or_records(self):
        rows = examples()
        win = summarize_burst(rows, "limited", N)
        self.assertEqual((win["complete"], win["samples"]), (18, 18))
        self.assertEqual(win["reserved"]["sends"], 168)
        self.assertEqual(win["ordinary"]["matched"], 168)
        for patch in (dict(total=False), dict(day=False), dict(week=False), dict(month=False),
                      dict(paid=False), dict(active=1), dict(captured=15), dict(journal=17),
                      dict(matched=14), dict(logs=17), dict(attempts=15), dict(dropped=1), dict(attempt_drops=1)):
            with self.subTest(patch=patch):
                result = summarize_burst(rows[:-1] + [dict(rows[-1], **patch)], "limited", N)
                self.assertEqual(result["complete"], 17)
        rows[0].update(paid=False, active=1, matched=3)
        result = summarize_burst(rows, "limited", N)
        self.assertEqual(result["ordinary"]["complete"], 17)
        self.assertEqual(result["complete"], 18)
        self.assertEqual(result["ordinary"]["active"], 1)

    def test_no_replay_or_unproven_contention(self):
        rows = examples()
        for patch in (dict(mode="single"), dict(width=4), dict(elapsed_us=0), dict(observed_ms=2199),
                      dict(trial=1), dict(trial=4), dict(hold_ms=0), dict(reserve=1), dict(open_limit=5),
                      dict(delivered=15), dict(sends=17), dict(distinct=15), dict(holds=17), dict(day=1),
                      dict(used=0), dict(used=True), dict(blocked=0), dict(state="57P03"), dict(unexpected=1)):
            with self.subTest(patch=patch), self.assertRaises(RuntimeError):
                summarize_burst(rows[:-1] + [dict(rows[-1], **patch)], "limited", N)
        for patch in (dict(state="53300"), dict(used=1), dict(busy=1), dict(observed_ms=1), dict(blocked=1)):
            with self.subTest(patch=patch), self.assertRaises(RuntimeError):
                summarize_burst([dict(rows[0], **patch)] + rows[1:], "limited", N)
        with self.assertRaises(RuntimeError):
            summarize_burst(rows[:-1], "limited", N)
