import unittest

from capacity import N, summarize, summarize_study


def example(**changes):
    row = dict(
        Busy=12, State="53300", Status=200, Sends=1, Delivered=True, Paid=True, Used=True,
        Holds=1, Active=0, Captured=1, Journal=1, Logs=1, Attempts=1, Dropped=0, AttemptDrops=0,
    )
    return [dict(row, **changes)] + [row.copy() for _ in range(N - 1)]


class Capacity(unittest.TestCase):
    def test_study_never_averages_missing_or_failed_recovery(self):
        rows = [
            dict(result=record, hold_ms=ms, reserve=enabled, key_mode="single",
                 used=2 if enabled else 0, busy=0, observed_ms=ms, open_limit=4)
            for ms in (175, 700, 1400, 2200) for enabled in (False, True) for record in example()
        ]
        self.assertEqual(summarize_study(rows, "single")["complete"], 12)
        rows[-1]["result"]["Paid"] = False
        self.assertEqual(summarize_study(rows, "single")["complete"], 11)
        rows[-2]["result"]["Journal"] = 2
        self.assertEqual(summarize_study(rows, "single")["complete"], 10)
        for changes in ({"reserve": False}, {"hold_ms": 700}, {"used": -1}, {"busy": True}, {"open_limit": 5},
                        {"reserve": 1}, {"key_mode": "limited"}, {"observed_ms": 2199}, {"used": 0}):
            with self.subTest(changes=changes), self.assertRaises(RuntimeError):
                summarize_study(rows[:-1] + [dict(rows[-1], **changes)], "single")
        with self.assertRaises(RuntimeError):
            summarize_study(rows[:-1], "single")
        with self.assertRaises(RuntimeError):
            summarize_study([dict(rows[0], used=1)] + rows[1:], "single")

    def test_requires_confirmation_of_pressure_and_one_delivery(self):
        for rows in [example()[:-1], example(Busy=0), example(State="40001"), example(Sends=2),
                     example(Delivered=1), example(Status=500), example(Holds=True), example(Unknown=3)]:
            with self.assertRaises(RuntimeError):
                summarize(rows)

    def test_requires_full_ledger_and_telemetry(self):
        self.assertEqual(summarize(example()), dict(samples=N, complete=N, active=0))
        for missing in [
            dict(Paid=False), dict(Used=False), dict(Active=1), dict(Captured=0), dict(Journal=2),
            dict(Logs=0), dict(Attempts=2), dict(Dropped=1), dict(AttemptDrops=1),
        ]:
            self.assertEqual(summarize(example(**missing))["complete"], N - 1)
