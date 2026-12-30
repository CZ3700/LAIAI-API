import copy
from pathlib import Path
from tempfile import TemporaryDirectory
from types import SimpleNamespace
import unittest
from unittest.mock import patch

import sweep


def sample(count=75600):
    return dict(missing=[], row=dict(requests=count, successes=count, p95_ms=21.0, seconds=601,
                                    duplicate_effects=0, false_successes=0, post_commit_replays=0),
                stats=dict(warm_offers=count//10, warm_successes=count//10, lag_violations=0,
                           upstream_received=count, attempts=count, target_correct=1, bad_writes=0,
                           warm_bad_writes=0))


class SustainedCapacity(unittest.TestCase):
    def setUp(self):
        self.arms = {arm: sample() for arm in sweep.ladder.ARMS}
        self.pilot = dict(revisions={"candidate": "a"}, settings=dict(
            profile="default", nodes=1, seed=17, grace_ms=1000, rate_table={}, mode="pilot",
            min_requests=100, min_inject_s=5, warmup_s=2, max_lag_ms=25, corpus="mixed",
            binaries={"driver": "sealed"}, go_memory_mib=2048))

    def test_window_and_registered_build(self):
        reg = sweep.registration(self.pilot, "json", 1260, 0)
        self.assertEqual(reg["plans"][0]["count"], 75600)
        self.assertEqual(reg["plans"][0]["inject_ns"], 600_000_000_000)
        self.assertEqual(reg["plans"][0]["warm_n"], 7560)
        self.assertEqual(reg["plans"][0]["warm_ns"], 60_000_000_000)
        sweep.validate(reg, self.pilot, "json", 1260, 0)
        for group, field, wrong in (("revisions", "candidate", "b"),
                                    ("settings", "max_lag_ms", 100),
                                    ("settings", "go_memory_mib", 4096),
                                    ("settings", "binaries", {"driver": "other"}),
                                    ("settings", "seed", 20)):
            changed = copy.deepcopy(reg)
            changed[group][field] = wrong
            with self.assertRaises(ValueError):
                sweep.validate(changed, self.pilot, "json", 1260, 0)
        reg["plans"][0]["count"] -= 1
        with self.assertRaises(ValueError):
            sweep.validate(reg, self.pilot, "json", 1260, 0)

    def test_decimal_offers_and_binary_search(self):
        search = sweep.Search(45, 6)
        self.assertEqual(search.rate(), 270)
        search.record("pass")
        self.assertEqual(search.rate(), 324)
        search.record("below_target")
        self.assertEqual(search.rate(), 297)
        search.record("pass")
        self.assertEqual(search.rate(), 310)
        self.assertEqual(sweep.registration(self.pilot, "long", 297, 2)["plans"][0]["count"], 17820)
        search.record("below_target")
        search.record("pass")
        search.record("pass")
        self.assertIsNone(search.rate())
        self.assertEqual(search.summary()["stop"], "step_limit")
        self.assertEqual(search.summary()["common_upper_failed_rps"], 31)
        with self.assertRaises(ValueError):
            search.record("pass")

    def test_never_skip_failed_first_or_lost_measurement(self):
        for status, reason in (("below_target", "first_failed"), ("measurement_invalid", "invalid"),
                               ("guard_violation", "guard_violation")):
            search = sweep.Search(210, 6)
            search.record(status)
            self.assertIsNone(search.rate())
            self.assertEqual(search.summary()["stop"], reason)
            self.assertIsNone(search.summary()["common_lower_rps"])
        search = sweep.Search(210, 5)
        search.record("pass")
        search.record("measurement_invalid")
        self.assertIsNone(search.rate())
        self.assertEqual(search.summary()["common_lower_rps"], 126)
        self.assertIsNone(search.summary()["common_upper_failed_rps"])

    def test_bisection_stops_inside_one_percent(self):
        search = sweep.Search(210, 9)
        search.record("pass")
        search.record("below_target")
        while search.rate() is not None:
            search.record("pass")
        summary = search.summary()
        self.assertEqual(summary["stop"], "bracketed")
        self.assertLessEqual(summary["common_upper_failed_rps"], summary["common_lower_rps"] * 1.01)

    def test_all_arms_and_thresholds(self):
        self.assertEqual(sweep.assess("json", 1260, self.arms)["status"], "pass")
        row = self.arms["laiai_base"]["row"]
        row["successes"] -= 75
        row["p95_ms"] = 75
        self.assertEqual(sweep.assess("json", 1260, self.arms)["status"], "pass")
        row["successes"] -= 1
        self.assertEqual(sweep.assess("json", 1260, self.arms)["status"], "below_target")
        row["successes"] += 1
        row["p95_ms"] = 75.0001
        self.assertEqual(sweep.assess("json", 1260, self.arms)["status"], "below_target")
        del self.arms["new_api"]
        with self.assertRaises(ValueError):
            sweep.assess("json", 1260, self.arms)

    def test_observability_and_guardrails_take_precedence(self):
        self.arms["laiai_base"]["row"]["p95_ms"] = 700
        self.arms["new_api"]["missing"] = ["scheduler lag"]
        self.assertEqual(sweep.assess("json", 1260, self.arms)["status"], "measurement_invalid")
        self.arms["candidate"]["row"]["duplicate_effects"] = 1
        self.assertEqual(sweep.assess("json", 1260, self.arms)["status"], "guard_violation")
        self.arms["candidate"]["row"]["duplicate_effects"] = 0
        self.arms["new_api"]["stats"]["warm_guard_lower_bounds"] = {"false_successes": 1}
        self.assertEqual(sweep.assess("json", 1260, self.arms)["status"], "guard_violation")

    def test_no_implicit_window_changes(self):
        for key, wrong in (("requests", 75599), ("seconds", 600.9)):
            with self.assertRaises(ValueError):
                arms = copy.deepcopy(self.arms)
                arms["new_api"]["row"][key] = wrong
                sweep.assess("json", 1260, arms)
        self.arms["candidate"]["stats"]["warm_offers"] = 123
        with self.assertRaises(ValueError):
            sweep.assess("json", 1260, self.arms)

    def test_replay_rejects_tampering_and_extra_steps(self):
        # No gateway or external source. Exercise the complete search, its
        # offline reconstruction, a forged result and an undeclared trial.
        with TemporaryDirectory() as where:
            args = SimpleNamespace(out=Path(where) / "test", verify=False)

            def init(_):
                return {"steps": 3}, self.pilot, sweep.Search(210, 3)

            def measure(arg, pilot, rate, index):
                self.assertEqual(rate, [1260, 1512, 1386][index])
                if not arg.verify:
                    (args.out / f"step-{index+1:02d}").mkdir()
                return dict(status=["pass", "below_target", "pass"][index], offered_rps=rate / 10)

            with patch.object(sweep, "setup", init), patch.object(sweep, "measure", measure), \
                    patch("builtins.print"):
                self.assertEqual(sweep.exercise(args), 0)
                args.verify = True
                self.assertEqual(sweep.exercise(args), 0)
                path = args.out / "summary.json"
                original = sweep.read(path)
                self.assertEqual(original["common_lower_rps"], 138.6)
                sweep.replay.write_json(path, dict(original, common_lower_rps=151.2))
                with self.assertRaisesRegex(ValueError, "changed capacity result"):
                    sweep.exercise(args)
                sweep.replay.write_json(path, original)
                (args.out / "step-04").mkdir()
                with self.assertRaisesRegex(ValueError, "trial count mismatch"):
                    sweep.exercise(args)

    def test_all_seeds_and_windows(self):
        for level in sweep.ladder.LEVELS:
            for scene, common in level.items():
                search = sweep.Search(common, 10)
                for index in range(10):
                    plan = sweep.registration(self.pilot, scene, search.rate(), index)["plans"][0]
                    self.assertEqual(plan["inject_ns"], 600_000_000_000)
                    self.assertEqual(sorted(plan["arms"]), sorted(self.arms))
                    search.record("pass")
                self.assertEqual(search.stop, "step_limit")
