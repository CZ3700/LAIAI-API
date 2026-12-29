import copy
from pathlib import Path
import tempfile
import unittest

import suite


class PairedStudy(unittest.TestCase):
    def setUp(self):
        self.cap = {s: 100 for s in suite.replay.SCENES}
        self.cap["long"] = 45
        self.settings = dict(mode="pilot", min_requests=100, min_inject_s=5,
                             warmup_s=2, grace_ms=1000, nodes=1, profile="default", max_lag_ms=25,
                             binaries={"candidate": "x"}, cpu_runtime_threads=2, corpus="mixed",
                             rate_table={}, seed=17, go_memory_mib=2048)
        self.reg = dict(revisions=dict(candidate="a", laiai_base="b", new_api="c"), settings=self.settings)
        self.trial = copy.deepcopy(self.reg)
        self.trial["settings"].update(mode="short-study", min_requests=1000, min_inject_s=0, warmup_s=60,
                                      rate_table=suite.replay.rates_for(suite.replay.SCENES, self.cap))
        self.trial["plans"] = suite.plans(self.trial["settings"])

    def test_volume_warmup_and_window(self):
        result = suite.validate(self.reg, self.trial, "default-1", self.cap)
        self.assertEqual(result["timed_offers"], 600000)
        self.assertEqual(result["warm_offers"], 48060)
        expected = 900 + 60000 * (4/100 + 1/45) * (1/.6 + 1/1.1)
        self.assertAlmostEqual(result["nominal_seconds"], expected, places=5)

    def test_binding(self):
        for key, value in (("nodes", 2), ("profile", "tuned"), ("warmup_s", 59),
                           ("min_inject_s", 20), ("grace_ms", 999), ("seed", 18),
                           ("max_lag_ms", 26), ("binaries", {"candidate": "y"}),
                           ("corpus", "repeat"), ("rate_table", {})):
            trial = copy.deepcopy(self.trial)
            trial["settings"][key] = value
            with self.subTest(change=key), self.assertRaises(ValueError):
                suite.validate(self.reg, trial, "default-1", self.cap)

    def test_lost_or_changed_plan(self):
        for key, value in (("scene", "tools"), ("warm_ns", 0), ("count", 999),
                           ("rate", 61), ("phase", "congested"), ("arms", ["new_api"])):
            trial = copy.deepcopy(self.trial)
            trial["plans"][0][key] = value
            with self.subTest(change=key), self.assertRaises(ValueError):
                suite.validate(self.reg, trial, "default-1", self.cap)
        self.trial["plans"].pop()
        with self.assertRaises(ValueError):
            suite.validate(self.reg, self.trial, "default-1", self.cap)

    def test_no_calibration_no_default_rate(self):
        for rate in (None, 0, 15, False):
            with self.subTest(rate=rate), self.assertRaises(ValueError):
                suite.rates(dict(self.cap, json=rate))

    def test_seal_hash(self):
        with tempfile.TemporaryDirectory() as d:
            folder = Path(d)
            suite.replay.write_json(folder / "registration.json", self.trial)
            (folder / "registration.sha256").write_text(suite.replay.fingerprint(self.trial))
            self.assertEqual(suite.read_registration(folder), self.trial)
            self.trial["plans"].pop()
            suite.replay.write_json(folder / "registration.json", self.trial)
            with self.assertRaises(ValueError):
                suite.read_registration(folder)
