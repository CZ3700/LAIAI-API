import unittest

from shared_pool import summarize_pair


def samples():
    out = []
    for trial in range(1, 4):
        for on in (False, True):
            workers = [
                dict(
                    delivered=[8, 64, 8, 8],
                    limit=4,
                    ready=on,
                    used=4 if on else 0,
                    busy=0,
                    drops=0,
                    attempt_drops=0,
                    failures=0,
                    unclear=0,
                    drain_failed=False,
                )
                for _ in range(2)
            ]
            out.append(
                dict(
                    mode="coalesced",
                    trial=trial,
                    reserve=on,
                    workers=workers,
                    steady_us=50000,
                    latency_us=[500] * 128,
                    recover_us=10000,
                    hold_ms=2200,
                    observed_ms=2201,
                    state="53300",
                    blocked=9,
                    sends=176,
                    distinct=176,
                    holds=176,
                    active=0,
                    captured=176,
                    journal=176,
                    logs=176,
                    attempts=176,
                    matched=[16, 128, 16, 16],
                    cursors=2,
                    paid=True,
                    total=True,
                    day=True,
                    week=True,
                    month=True,
                )
            )
    return out


class SharedPool(unittest.TestCase):
    def test_compare_by_phase_and_independent_gateway(self):
        rows = samples()
        x = summarize_pair(rows, "coalesced", 3)
        self.assertEqual((x["samples"], x["complete"]), (3, 3))
        self.assertEqual(x["reserved"]["delivered"], 528)
        self.assertEqual(x["reserved"]["steady_rps"], [2560, 2560, 2560])
        self.assertEqual(x["reserved"]["steady_p95_us"], [500] * 3)
        self.assertEqual(x["ordinary"]["matched"], [48, 384, 48, 48])
        rows[0].update(active=3, captured=173, matched=[16, 128, 13, 16], paid=False)
        rows[-1]["workers"][1]["unclear"] = 1
        y = summarize_pair(rows, "coalesced", 3)
        self.assertEqual(y["complete"], 2)
        self.assertEqual(y["ordinary"]["active"], 3)
        self.assertEqual(y["ordinary"]["matched"][2], 45)

    def test_invalid_execution_does_not_count(self):
        for patch in (
            dict(trial=2),
            dict(reserve=1),
            dict(mode="single"),
            dict(observed_ms=2199),
            dict(hold_ms=1),
            dict(sends=177),
            dict(distinct=175),
            dict(state=""),
            dict(latency_us=[1] * 127),
            dict(steady_us=0),
            dict(recover_us=True),
            dict(blocked=0),
            dict(matched=[16, 128, 16, 17]),
            dict(workers=[]),
            dict(month=1),
            dict(extra=0),
        ):
            with self.subTest(patch=patch), self.assertRaises(RuntimeError):
                rows = samples()
                rows[-1].update(patch)
                summarize_pair(rows, "coalesced", 3)
        for patch in (
            dict(delivered=[8, 64, 8, 7]),
            dict(limit=5),
            dict(used=0),
            dict(ready=False),
            dict(used=True),
        ):
            with self.subTest(patch=patch), self.assertRaises(RuntimeError):
                rows = samples()
                rows[-1]["workers"][0].update(patch)
                summarize_pair(rows, "coalesced", 3)
        with self.assertRaises(RuntimeError):
            summarize_pair(samples()[:-1], "coalesced", 3)

    def test_full_reconciliation_required(self):
        for change in (
            dict(cursors=1),
            dict(active=1),
            dict(captured=177),
            dict(journal=175),
            dict(total=False),
            dict(day=False),
            dict(week=False),
            dict(month=False),
            dict(paid=False),
            dict(logs=175),
            dict(attempts=177),
            dict(matched=[16, 127, 16, 16]),
        ):
            with self.subTest(change=change):
                rows = samples()
                rows[-1].update(change)
                self.assertEqual(summarize_pair(rows, "coalesced", 3)["complete"], 2)
