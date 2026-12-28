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

    def test_isolated_partition_needs_a_linux_guest_and_two_cores(self):
        opt = {"R14_CPU_PARTITION": "linux-8-isolated"}
        with patch("affinity.platform.system", return_value="Linux") as system, patch(
            "affinity.os.sched_getaffinity", create=True, return_value=set(range(8))
        ):
            self.assertEqual(cpu_partition(2, opt), opt["R14_CPU_PARTITION"])
            self.assertRaises(ValueError, cpu_partition, 4, opt)
            system.return_value = "Darwin"
            self.assertRaises(ValueError, cpu_partition, 2, opt)

    def isolated_pair(self, nodes, seq=0):
        peers = self.pair(seq, 100, nodes)
        masks = service_masks("linux-8", nodes)
        for arm, peer in enumerate(peers.values()):
            window = peer["stats"]["window"]
            start = 10 * arm + 1
            pids = list(range(start, start + len(masks)))
            snapshot = [
                dict(namespace=100 + pid, pid=pid, worker=200 + pid, members=[pid, 200 + pid],
                     quota_us=200000 // nodes, period_us=100000, memory_bytes=2**31 // nodes,
                     swap_bytes=0, oom=0, oom_kill=0, usage_us=20 + seq, throttled=0, rss_cache_bytes=123)
                for pid in pids[3:3 + nodes]
            ]
            window.update(
                processes=pids, driver_procs=2, affinity=dict(before=masks, after=masks),
                cgroups=dict(controller=1, before=snapshot, after=deepcopy(snapshot)),
            )
        return peers

    def test_isolated_gateway_evidence_must_match_each_process_and_budget(self):
        for nodes in (1, 2):
            settings = dict(mode="short-study", nodes=nodes, cpu_partition="linux-8-isolated",
                            cpu_runtime_threads=2, go_memory_mib=2048, client_runtime_threads=2,
                            resource_boundary="cgroup v2 per gateway node")
            prior = self.isolated_pair(nodes)
            for defect in ("missing", "mismatched"):
                peers = self.isolated_pair(nodes, 1)
                candidate = peers["candidate"]
                balances = candidate["stats"]["balances"]
                if defect == "missing":
                    balances.pop()
                else:
                    balances[-3]["units"]["A"] -= 1
                validate_sessions(peers, ARMS, settings, prior)
                self.assertEqual(candidate["missing"], ["retry balance changed outside a registered window"])
            for when in ("before", "after"):
                for key, value in (("namespace", 1), ("pid", 0), ("worker", False), ("members", [8]),
                                   ("quota_us", 300000), ("period_us", 0), ("memory_bytes", 99),
                                   ("swap_bytes", 1), ("oom", 1), ("oom_kill", 1),
                                   ("usage_us", 0), ("throttled", -1), ("rss_cache_bytes", "0")):
                    peers = self.isolated_pair(nodes, 1)
                    peers["new_api"]["stats"]["window"]["cgroups"][when][-1][key] = value
                    validate_sessions(peers, ARMS, settings, prior)
                    self.assertTrue(peers["new_api"]["missing"], (nodes, when, key))
            for which in ("ok", "lost", "short", "reused", "restart", "driver", "unregistered", "same"):
                previous = {} if which in ("reused", "same") else prior
                peers, config = self.isolated_pair(nodes, int(bool(previous))), dict(settings)
                window = peers["new_api"]["stats"]["window"]
                groups = window["cgroups"]
                if which == "lost":
                    del window["cgroups"]
                elif which == "short":
                    groups["after"].pop()
                elif which == "reused":
                    for when in ("before", "after"):
                        groups[when][0]["namespace"] = peers["candidate"]["stats"]["window"]["cgroups"][when][0]["namespace"]
                elif which == "restart":
                    for when in ("before", "after"):
                        groups[when][-1]["namespace"] += 500
                elif which == "driver":
                    config["client_runtime_threads"] = 4
                elif which == "unregistered":
                    config["cpu_partition"] = "linux-8"
                elif which == "same" and nodes == 2:
                    for when in ("before", "after"):
                        groups[when][1]["namespace"] = groups[when][0]["namespace"]
                validate_sessions(peers, ARMS, config, previous)
                self.assertEqual(any(peer["missing"] for peer in peers.values()),
                                 which != "ok" and (which != "same" or nodes == 2), (nodes, which))

    def test_worker_accepts_only_fixed_slots_and_trial_directories(self):
        from gateway_node import address, parse_request

        self.assertEqual(parse_request(b"r14-0a_bcdef default"), (Path("/tmp/r14-0a_bcdef"), "default"))
        self.assertEqual(parse_request(b"r14-aaaaaaaa tuned"), (Path("/tmp/r14-aaaaaaaa"), "tuned"))
        for request in (b"/tmp/r14-aaaaaaaa tuned", b"r14-aaaaaaaa default extra", b"r14-../../a1 tuned",
                        b"r14-aaaaaaaa\ntuned", b"r14-aaaaaaaa custom", b"r14-aaaaaaaa tuned\x00"):
            self.assertRaises(RuntimeError, parse_request, request)
        endpoints = {address(arm, n, i) for arm in ARMS for n in (1, 2) for i in range(1, n + 1)}
        self.assertEqual(len(endpoints), 9)
        for args in (("unknown", 1, 1), ("candidate", 2, 0), ("new_api", 1, 2), ("laiai_base", 3, 1)):
            self.assertRaises(RuntimeError, address, *args)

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

    def pair(self, seq, stock, nodes=1):
        peers = {}
        for n, arm in enumerate(ARMS):

            def marker(stage):
                return {"marker": f"{stage}-{seq}", "units": dict.fromkeys("ABCD", stock)}

            start = seq * 100 + n * 20
            peers[arm] = dict(
                missing=[],
                stats=dict(
                    warm_offers=0,
                    balances=[marker(stage) for _ in range(nodes) for stage in ("pre", "begin", "end")],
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
