import copy
import math
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import observations as obs
import suite


def sample(nodes=1):
    usage = dict(peak_rss=2048, peak=6, goroutines=14, fds=8)
    stats = dict(resources=dict(nodes=[usage.copy() for _ in range(nodes)],
                                cpu_seconds_per_10k=25, allocations_per_request=200,
                                bytes_per_request=800),
                 attempts=1050, upstream_received=1050, target_correct=1049/1050,
                 goodput_per_second=98.9, rejected=4, lag_violations=0, bad_writes=0,
                 completion=dict(on_time=989, late_valid=3, http_error=4,
                                 invalid_content=1, no_response=2, not_started=1))
    for key in obs.DELAYS:
        stats[key] = {"50": 1.2, "95": 2.5, "99": 4}
    return dict(row=dict(requests=1000, successes=989, p95_ms=2.5), stats=stats, missing=[])


def fixture():
    cap = dict.fromkeys(suite.replay.SCENES, 100)
    cap["long"] = 36
    settings = dict(rate_table=suite.rates(cap), nodes=1)
    reg = dict(plans=suite.plans(settings), settings=settings)
    pairs = []
    for i, plan in enumerate(reg["plans"]):
        key = format(i, "064x")
        pair = dict(workload_id=key, arms={})
        for arm in suite.replay.ARMS:
            v = sample()
            v["row"].update(arm=arm, workload_id=key, scene=plan["scene"],
                            phase=plan["phase"], round=plan["round"])
            pair["arms"][arm] = v
        pairs.append(pair)
    return reg, pairs


class Observations(unittest.TestCase):
    def test_short_windows_are_the_sample_units(self):
        rows = [sample() for _ in range(20)]
        for i, r in enumerate(rows):
            r["stats"]["first_ms"]["99"] += i
        result = obs.summarize(rows, 1)
        self.assertEqual(result["offered"], 20000)
        self.assertEqual(result["completion"]["on_time"], 19780)
        self.assertEqual(result["completion"]["late_valid"], 60)
        self.assertEqual(result["completion"]["not_started"], 20)
        self.assertEqual(result["upstream_received"], 21000)
        self.assertEqual(result["metrics"]["first_ms_p99"]["median"], 13.5)
        self.assertEqual(result["metrics"]["first_ms_p99"]["rank"], 1)
        self.assertEqual(result["metrics"]["first_ms_p99"]["low"], 4)
        self.assertEqual(result["metrics"]["first_ms_p99"]["high"], 23)
        self.assertAlmostEqual(result["metrics"]["target_correct"]["median"], 1049/1050)

    def test_node_maxima_are_not_summed(self):
        rows = [sample(2) for _ in range(20)]
        for r in rows:
            r["stats"]["resources"]["nodes"][1].update(peak_rss=3072, peak=10, fds=4)
        m = obs.summarize(rows, 2)["metrics"]
        self.assertEqual(m["max_node_peak_rss"]["median"], 3072)
        self.assertEqual(m["max_node_peak"]["median"], 10)
        self.assertEqual(m["max_node_fds"]["median"], 8)
        self.assertEqual(m["cpu_seconds_per_10k"]["median"], 25)
        with self.assertRaises(ValueError):
            obs.summarize(rows, 1)

    def test_absence_never_turns_into_zero_or_filtered_interval(self):
        rows = [sample() for _ in range(20)]
        for v in rows:
            v["stats"]["interframe_ms"] = dict.fromkeys(("50", "95", "99"))
        rows[7]["stats"]["resources"] = None
        rows[7]["missing"] = ["resource markers missing"]
        rows[6]["stats"]["completion"] = None
        rows[6]["missing"] = ["inconsistent client completion"]
        rows[9]["stats"]["target_correct"] = None
        rows[9]["stats"]["upstream_received"] = 0
        t = obs.summarize(rows, 1)
        self.assertIsNone(t["completion"])
        self.assertEqual(t["missing_windows"], 2)
        self.assertEqual(t["completion_windows"], 19)
        m = t["metrics"]
        for key, n in (("max_node_peak_rss", 19), ("target_correct", 19), ("interframe_ms_p99", 0)):
            self.assertEqual(m[key], {"observed": n})
        self.assertEqual(m["first_ms_p95"]["observed"], 20)

    def test_negative_resource_delta_is_not_zero(self):
        rows = [sample() for _ in range(20)]
        rows[2]["stats"]["resources"]["cpu_seconds_per_10k"] = -0.1
        rows[2]["missing"] = ["resource clock or counter reset"]
        self.assertEqual(obs.summarize(rows, 1)["metrics"]["cpu_seconds_per_10k"], {"observed": 19})
        rows[2]["stats"]["first_ms"]["99"] = math.nan
        with self.assertRaises(ValueError):
            obs.summarize(rows, 1)

    def test_completeness_and_accounting(self):
        rows = [sample() for _ in range(20)]
        with self.assertRaises(ValueError):
            obs.summarize(rows[:-1], 1)
        bad = rows[0]["stats"]["completion"]
        for change in (dict(on_time=988, http_error=5), dict(late_valid=4),
                       dict(invalid_content=True), dict(invalid_content=-1, http_error=6)):
            with self.subTest(change=change), self.assertRaises(ValueError):
                rows[0]["stats"]["completion"] = dict(bad, **change)
                obs.summarize(rows, 1)

    def test_all_rounds_and_arms_in_registration_order(self):
        reg, pairs = fixture()
        group = obs.summarize_group(reg, pairs)
        self.assertEqual(len(group), 10)
        self.assertEqual(sum(v["offered"] for r in group for v in r["arms"].values()), 600000)
        self.assertEqual({(r["scene"], r["phase"]) for r in group},
                         {(s, p) for s in suite.replay.SCENES for p in suite.replay.PHASES})
        for invalid in (pairs[:-1], pairs+[pairs[0]], pairs[::-1], [pairs[1]]+pairs[1:]):
            with self.assertRaises(ValueError):
                obs.summarize_group(reg, invalid)
        for change in ({"round": 2}, {"arm": "new_api"}, {"workload_id": "bad"}):
            row = pairs[0]["arms"]["candidate"]["row"]
            with self.subTest(change=change), patch.dict(row, change), self.assertRaises(ValueError):
                obs.summarize_group(reg, pairs)
        del pairs[0]["arms"]["new_api"]
        with self.assertRaises(ValueError):
            obs.summarize_group(reg, pairs)

    def test_result_codes_preserve_failures(self):
        results = {k: dict(verdict="lead", missing=0, violations=0) for k in suite.GROUPS}
        self.assertEqual(obs.code(results), 0)
        for update, expected in ((dict(missing=1), 2), (dict(verdict="insufficient"), 2),
                                 (dict(violations=1), 1), (dict(verdict="failed"), 1)):
            with patch.dict(results["default-1"], update):
                self.assertEqual(obs.code(results), expected)
        results["default-1"]["missing"] = 3
        results["tuned-2"]["violations"] = 1
        self.assertEqual(obs.code(results), 1)
        del results["default-1"]
        with self.assertRaises(ValueError):
            obs.code(results)

    def test_read_only_recheck(self):
        with tempfile.TemporaryDirectory() as name:
            folder = Path(name)
            reg, pairs = fixture()
            suite.replay.write_json(folder / "registration.json", reg)
            (folder / "registration.sha256").write_text(suite.replay.fingerprint(reg))
            for i, v in enumerate(pairs):
                sub = folder / "blocks" / f"{i:04d}"
                sub.mkdir(parents=True)
                suite.replay.write_json(sub / "pair.json", v)
            before = obs.snapshot(folder)
            with self.assertRaises(ValueError):
                obs.read_group(folder, before, "f"*64)
            self.assertEqual(len(obs.read_group(folder, before, suite.replay.fingerprint(reg))), 10)
            modified = copy.deepcopy(pairs[3])
            modified["arms"]["candidate"]["stats"]["first_ms"]["99"] = 45
            suite.replay.write_json(folder / "blocks/0003/pair.json", modified)
            with self.assertRaises(ValueError):
                obs.read_group(folder, before, suite.replay.fingerprint(reg))


if __name__ == "__main__":
    unittest.main()
