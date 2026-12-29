import unittest

from check_recovery import MODES, counts, passed


class RecoveryTest(unittest.TestCase):
    def test_reconcile_both_arms_and_all_windows(self):
        group = dict(ordinary=dict(complete=3), reserved=dict(complete=3))
        windows = {str(x): group for x in [175, 700, 1400, 2200]}
        self.assertEqual(counts(group, "pair"), dict(ordinary=3, reserved=3))
        self.assertEqual(counts(group, "burst"), dict(ordinary=3, reserved=3))
        windows["2200"] = dict(ordinary=dict(complete=2), reserved=dict(complete=3))
        actual = counts(dict(windows=windows), "study")
        self.assertEqual(actual, dict(ordinary=11, reserved=12))

    def test_keeps_failures_of_unreserved_group(self):
        rows = {mode: dict(ordinary=3, reserved=3, samples=3) for mode in MODES}
        self.assertTrue(passed(rows))
        for mode in MODES:
            for key in ("ordinary", "reserved", "samples"):
                with self.subTest(mode=mode, field=key):
                    changed = {**rows, mode: {**rows[mode], key: 2}}
                    self.assertFalse(passed(changed))
            self.assertFalse(passed({k: v for k, v in rows.items() if k != mode}))
        self.assertFalse(passed({mode: dict(ordinary=0, reserved=0, samples=0) for mode in MODES}))
