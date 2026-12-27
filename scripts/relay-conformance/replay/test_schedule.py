import unittest
from types import SimpleNamespace

from run import SCENES, schedule, rates_for, plan_for, check_plan, smoke_passed


class Schedule(unittest.TestCase):
    def setUp(self):
        self.args = SimpleNamespace(
            mode="short-study",
            scenes=SCENES,
            phases=("steady", "congested"),
            rounds=20,
            warmup_s=60,
            requests=1000,
            inject_s=0,
            grace_ms=1000,
            seed=17,
        )
        self.rates = rates_for(SCENES, {k: 100 for k in SCENES})

    def test_locked_short(self):
        blocks = schedule(self.args, self.rates)
        self.assertEqual(len(blocks), 200)
        self.assertEqual(sum(x["warm_n"] > 0 for x in blocks), 5)
        self.assertTrue(all(len(set(x["arms"])) == 3 and x["count"] >= 1000 for x in blocks))
        self.assertEqual(blocks, schedule(self.args, self.rates))
        self.assertEqual(len({x["seed"] for x in blocks}), 200)
        self.assertEqual(self.rates["tools"], {"steady": 60, "congested": 110})
        for x in blocks:
            self.assertAlmostEqual(
                x["count"] * 1e9 / x["inject_ns"], self.rates[x["scene"]][x["phase"]], places=4
            )

    def test_registered_rate_overrides(self):
        fixed = {"steady": 120, "congested": 190}
        selected = rates_for(("json",), {"json": fixed})
        self.assertEqual(selected["json"], fixed)
        self.assertRaises(ValueError, rates_for, SCENES, {"json": fixed})
        self.assertRaises(ValueError, rates_for, ("json",), {"json": -2})

    def test_no_shortcuts_in_study(self):
        a = self.args
        a.mode, a.inject_s = "study", 120
        blocks = schedule(a, self.rates)
        self.assertTrue(all(x["warm_n"] and x["inject_ns"] >= 120_000_000_000 for x in blocks))
        for field, new in (("rounds", 19), ("requests", 999), ("scenes", ("sse",)), ("phases", ("steady",))):
            with self.subTest(field=field):
                old = getattr(a, field)
                setattr(a, field, new)
                self.assertRaises(ValueError, schedule, a, self.rates)
                setattr(a, field, old)

    def test_whole_smoke_requires_correct_delivery(self):
        observation = {
            "row": {
                "successes": 2,
                "requests": 2,
                "phase": "steady",
                "duplicate_effects": 0,
                "false_successes": 0,
                "post_commit_replays": 0,
            },
            "missing": [],
        }
        self.assertTrue(smoke_passed(observation))
        observation["row"]["false_successes"] = 1
        self.assertFalse(smoke_passed(observation))
        observation["row"].update(false_successes=0, successes=0)
        self.assertFalse(smoke_passed(observation))

    def test_missing_load_signature(self):
        p = plan_for(self.args, self.rates, "json", "steady", 2)
        p.update(count=1)
        b = dict(p, jobs=[{"at_ns": 0, "scene": "json", "ref": "foreign"}], warm=[])
        self.assertRaises((ValueError, RuntimeError), check_plan, p, b)

    def test_no_cutoff_drift(self):
        p = plan_for(self.args, self.rates, "json", "steady", 1)
        self.assertEqual(p["grace_ns"], 1_000_000_000)
        self.assertEqual(p["drain_ns"], 30_000_000_000)
        p2 = plan_for(self.args, self.rates, "json", "steady", 2)
        self.assertEqual((p["inject_ns"], p["grace_ns"]), (p2["inject_ns"], p2["grace_ns"]))
        self.assertEqual(p2["warm_n"], 0)


if __name__ == "__main__":
    unittest.main()
