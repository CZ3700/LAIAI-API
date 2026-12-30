import argparse
import unittest
from unittest.mock import call, patch

import ladder
from ladder import classify, choose, LEVELS, PROFILES, SCENES


class Ladder(unittest.TestCase):
    def arm(self):
        return dict(row=dict(requests=1000, successes=1000, p95_ms=30, duplicate_effects=0,
                        false_successes=0, post_commit_replays=0), missing=[],
                    stats=dict(warm_offers=100, warm_successes=100, lag_violations=0,
                               upstream_received=1000, attempts=1000, target_correct=1))

    def test_group_idle_seconds(self):
        self.assertEqual(ladder.idle_seconds("0"), 0)
        self.assertEqual(ladder.idle_seconds("300"), 300)
        for value in ("-1", "301", "1.5", "NaN"):
            with self.subTest(value=value), self.assertRaises(argparse.ArgumentTypeError):
                ladder.idle_seconds(value)

    def test_group_schedule(self):
        with (patch.object(ladder, "invoke") as invoke, patch.object(ladder.time, "sleep") as sleep,
              patch.object(ladder.time, "monotonic_ns", side_effect=[100, 75000000100] * 2),
              patch("builtins.print") as info):
            ladder.run_group(["base"], "level4-default-1", 3)
            for index in range(4):
                label = f"level{index + 1}-default-1"
                if index == 3:
                    label += ladder.RESERVE
                ladder.run_group(["test"], label, index, 75)
            self.assertEqual(sleep.call_args_list, [call(75)] * 2)
            self.assertEqual(invoke.call_args_list, [
                call([name], "--registered", allow=(0, 2)) for name in ["base"] + ["test"] * 4
            ])
            self.assertEqual(info.call_args_list, [
                call(f"PAUSE {label} seconds=75 elapsed_ns=75000000000", flush=True)
                for label in ("level3-default-1", "level4-default-1" + ladder.RESERVE)
            ])

    def test_interrupted_pause(self):
        with (patch.object(ladder, "invoke") as invoke, patch.object(ladder.time, "sleep"),
              patch.object(ladder.time, "monotonic_ns", side_effect=[0, 74999999999]),
              self.assertRaises(RuntimeError)):
            ladder.run_group(["test"], "level3-default-1", 2, 75)
        invoke.assert_not_called()

    def test_clean(self):
        self.assertEqual([], classify("json", self.arm()))

    def test_reject_unknown(self):
        arm = self.arm()
        arm["missing"] = ["lag"]
        self.assertTrue(classify("long", arm))
        arm["missing"] = []
        arm["row"]["duplicate_effects"] = None
        self.assertTrue(classify("long", arm))

    def test_targets(self):
        for field, x in (("p95_ms", 76),("successes", 998),("false_successes", 1),("post_commit_replays", 1)):
            arm = self.arm()
            arm["row"][field] = x
            self.assertTrue(classify("json", arm))
        for field, x in (("target_correct", None),("attempts", 1001),("warm_successes", 99),("lag_violations", 1)):
            arm = self.arm()
            arm["stats"][field] = x
            self.assertTrue(classify("json", arm))

    def test_stop_at_first_miss(self):
        grid = {(i, p, n, s): True for i in range(len(LEVELS))
                for p, n in PROFILES for s in SCENES}
        grid[1, "tuned", 2, "tools"] = False
        grid[0, "default", 1, "json"] = False
        result = choose(grid)
        self.assertEqual(result["tools"], LEVELS[0]["tools"])
        self.assertEqual(result["sse"], LEVELS[-1]["sse"])
        self.assertIsNone(result["json"])
        del grid[1, "default", 2, "tools"]
        with self.assertRaises(ValueError):
            choose(grid)

    def test_only_generator_lag_may_use_reserve(self):
        from ladder import category, can_repeat, ARMS
        from copy import deepcopy
        views = {a: self.arm() for a in ARMS}
        self.assertEqual(category("json", list(views.values())[0]), "pass")
        self.assertFalse(can_repeat("json", views))
        lost = views["candidate"]
        lost.update(missing=["late, missed or replayed client offer"])
        lost["stats"].update(lag_violations=1, bad_writes=0, warm_bad_writes=0,
                              observed_guard_lower_bounds=dict.fromkeys(
                                  ("post_commit_replays", "duplicate_effects", "false_successes"), 0))
        for f in ("post_commit_replays", "duplicate_effects", "false_successes"):
            lost["row"][f] = None
        self.assertEqual(category("json", lost), "measurement_invalid")
        self.assertFalse(can_repeat("json", views))
        lost["stats"]["warm_guard_lower_bounds"] = dict(lost["stats"]["observed_guard_lower_bounds"])
        self.assertTrue(can_repeat("json", views))
        for field, value in (("p95_ms", 76), ("successes", 998)):
            other = deepcopy(views)
            other["new_api"]["row"][field] = value
            self.assertFalse(can_repeat("json", other))
        lost["stats"]["bad_writes"] = 1
        self.assertFalse(can_repeat("json", views))
        lost["stats"]["bad_writes"] = 0
        lost["stats"]["observed_guard_lower_bounds"]["duplicate_effects"] = 1
        self.assertFalse(can_repeat("json", views))
        lost["missing"].append("gateway did not drain")
        self.assertFalse(can_repeat("json", views))

    def test_no_cross_profile_pooling(self):
        from ladder import check_settings
        expected = dict(nodes=1, profile="default", mode="pilot", min_requests=100,
                        min_inject_s=5, warmup_s=2, max_lag_ms=25, corpus="mixed")
        for key, value in (("profile", "tuned"), ("nodes", 2), ("mode", "smoke"),
                           ("min_requests", 90), ("warmup_s", 0), ("max_lag_ms", 99)):
            with self.assertRaises(ValueError):
                check_settings({**expected, key: value}, "default", 1)
        check_settings(expected, "default", 1)

    def test_offer_sizes_include_warmup(self):
        from ladder import check_offers
        sample = self.arm()
        plan = dict(warm_n=420, count=1050, warm_ns=2000000000, inject_ns=5000000000)
        sample["row"].update(requests=1050)
        with self.assertRaises(ValueError):
            check_offers(plan, [sample], 210)
        sample["stats"].update(warm_offers=420)
        check_offers(plan, [sample], 210)
        for key in plan:
            with self.assertRaises(ValueError):
                check_offers({**plan, key: plan[key] - 1}, [sample], 210)
        check_offers(dict(warm_n=36, count=100, warm_ns=2000000000, inject_ns=5555555556),
                     [dict(row=dict(requests=100), stats=dict(warm_offers=36))], 18)
