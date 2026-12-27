"""Failure controls for persistent short-window evidence."""

from copy import deepcopy
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

from build import ARMS
from affinity import child_placement, cpu_partition, service_masks
from cluster import preserve_record
from evidence import lines, validate_sessions


class SessionControls(unittest.TestCase):
    def test_partition_is_opt_in_and_applies_to_all_products(self):
        self.assertIsNone(cpu_partition(2, {}))
        self.assertRaises(ValueError, cpu_partition, 2, {"R14_CPU_PARTITION": "typo"})
        opt = {"R14_CPU_PARTITION": "linux-8"}
        with patch("affinity.platform.system", return_value="Linux"), patch(
            "affinity.os.sched_getaffinity", create=True, return_value=set(range(8))
        ) as allowed:
            self.assertEqual(cpu_partition(2, opt), "linux-8")
            self.assertRaises(ValueError, cpu_partition, 4, opt)
            allowed.return_value = {0, 1}
            self.assertRaises(ValueError, cpu_partition, 2, opt)
        self.assertEqual(service_masks("linux-8", 1), [[2, 3], [2, 3], [0, 1], [4, 5], [0, 1], [6, 7]])
        self.assertEqual(service_masks("linux-8", 2), [[2, 3], [2, 3], [0, 1], [4], [5], [0, 1], [6, 7]])
        self.assertRaises(ValueError, service_masks, "linux-8", 3)
        self.assertRaises(ValueError, service_masks, "unknown", 1)

    def test_partition_restores_controller_on_launch_error(self):
        before = set(range(8))
        with patch("affinity.os.sched_getaffinity", create=True, return_value=before), patch(
            "affinity.os.sched_setaffinity", create=True
        ) as change:
            with self.assertRaises(RuntimeError), child_placement([4, 5]):
                raise RuntimeError("failed to spawn")
            self.assertEqual([c.args for c in change.call_args_list], [(0, [4, 5]), (0, before)])

    def test_partition_evidence_rejects_drift_or_missing_samples(self):
        mask = service_masks("linux-8", 1)
        settings = {"mode": "short-study", "nodes": 1, "cpu_partition": "linux-8", "cpu_runtime_threads": 2}
        for when in ("before", "after"):
            for variant in ("ok", "missing", "shared", "unregistered", "type", "budget", "driver"):
                p = self.pair(0, 100)
                for peer in p.values():
                    peer["stats"]["window"]["driver_procs"] = 2
                    peer["stats"]["window"]["affinity"] = {"before": deepcopy(mask), "after": deepcopy(mask)}
                sample = p["new_api"]["stats"]["window"]["affinity"]
                config = dict(settings)
                if variant == "driver":
                    p["new_api"]["stats"]["window"]["driver_procs"] = 4
                elif variant == "missing":
                    del sample[when]
                elif variant == "shared":
                    sample[when][3] = [6, 7]
                elif variant == "unregistered":
                    del config["cpu_partition"]
                elif variant == "type":
                    sample[when][2][0] = False
                elif variant == "budget":
                    config["cpu_runtime_threads"] = 4
                validate_sessions(p, ARMS, config, {})
                self.assertEqual(bool(p["new_api"]["missing"]), variant != "ok")

    def test_raw_archive_round_trip(self):
        with TemporaryDirectory() as folder:
            dest = Path(folder) / "evidence.jsonl"
            src = Path(folder) / "input.jsonl"
            records = [{"ref": str(i), "a": i} for i in range(10)]
            src.write_text("".join(json.dumps(r) + "\n" for r in records))
            preserve_record(src, dest, True)
            self.assertFalse(src.exists())
            self.assertTrue(Path(str(dest) + ".gz").is_file())
            self.assertEqual(lines(dest), records)
            dest.write_text('{"ref":"conflict"}\n')
            self.assertRaises(ValueError, lines, dest)

    def pair(self, seq, stock):
        peers = {}
        for n, arm in enumerate(ARMS):

            def marker(stage):
                return {"marker": f"{stage}-{seq}", "units": dict.fromkeys("ABCD", stock)}

            start = seq * 100 + n * 20
            peers[arm] = dict(
                missing=[],
                stats=dict(
                    warm_offers=0,
                    balances=[marker(stage) for stage in ("pre", "begin", "end")],
                    window=dict(
                        driver_procs=4,
                        sequence=seq,
                        open_ns=start,
                        closed_ns=start + 10,
                        processes=list(range(6 * n + 1, 6 * n + 7)),
                    ),
                ),
            )
        return peers

    def test_continuous_budget_and_processes(self):
        prior = self.pair(0, 100)
        for item in prior.values():
            item["stats"]["balances"][-1]["units"] = dict.fromkeys("ABCD", 80)
        current = self.pair(1, 80)

        def check(peers):
            validate_sessions(peers, ARMS, {"mode": "short-study", "nodes": 1}, prior)
            return any(x["missing"] for x in peers.values())

        self.assertFalse(check(current))
        self.assertTrue(check(self.pair(1, 100)))
        bad = deepcopy(current)
        bad["new_api"]["stats"]["window"]["processes"][1] = 500
        self.assertTrue(check(bad))
        bad = deepcopy(current)
        bad["laiai_base"]["stats"]["window"]["open_ns"] = 102
        self.assertTrue(check(bad))


if __name__ == "__main__":
    unittest.main()
