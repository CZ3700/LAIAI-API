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

    def billed_pair(self, seq, before=0, *, scene="json", fee=665600, warm=0, on_time=1, late=0):
        peers = self.pair(seq, 100)
        for arm in ("candidate", "laiai_base"):
            count = before + warm + on_time + late
            spent = count * fee
            peers[arm]["row"] = dict(scene=scene, successes=on_time)
            stats = peers[arm]["stats"]
            stats.update(late_valid=late, warm_offers=warm)
            if warm:
                stats["warm_successes"] = warm
            stats["settlement"] = dict(
                keys=1, accounts=1, active=0, held=0, captured=count, entries=count,
                reserved_spent=spent, journal_spent=spent, overage=0, key_spent=spent, balance_spent=spent,
            )
        return peers

    def check_usage(self, peers, previous=None, mode="short-study"):
        settings = dict(nodes=1, mode=mode, settlement_observation="usage-delta-v1")
        validate_sessions(peers, ARMS, settings, previous or {})
        self.assertEqual(peers["new_api"]["missing"], [])
        self.assertNotIn("settlement_window", peers["new_api"]["stats"])

    def test_usage_windows_with_warm_and_late_completions(self):
        for scene, fee in (("json", 665600), ("sse", 665600), ("tools", 665600),
                           ("long", 7168000), ("embeddings", 51200)):
            peers = self.billed_pair(0, scene=scene, fee=fee, warm=2, on_time=3, late=1)
            self.check_usage(peers)
            for arm in ("candidate", "laiai_base"):
                self.assertEqual(peers[arm]["missing"], [])
                self.assertEqual(peers[arm]["stats"]["settlement_window"],
                                 dict(captures=6, spent=fee * 6, overage=0))

    def test_usage_windows_cannot_reuse_or_double_count_prior_captures(self):
        previous = self.billed_pair(0, on_time=100)
        original = deepcopy(previous)
        for extra in (-1, 1):
            for arm in ("candidate", "laiai_base"):
                peers = self.billed_pair(1, before=100)
                # One fewer or one extra capture, with matching aggregate journals.
                changed = self.billed_pair(1, before=100 + extra)
                peers[arm]["stats"]["settlement"] = changed[arm]["stats"]["settlement"]
                self.check_usage(peers, previous)
                self.assertIn("unreconciled settlement change", peers[arm]["missing"])
                self.assertNotIn("settlement_window", peers[arm]["stats"])
                other = "candidate" if arm == "laiai_base" else "laiai_base"
                self.assertEqual(peers[other]["missing"], [])
        self.assertEqual(previous, original)

    def test_usage_windows_reject_balanced_but_incorrect_price(self):
        for delta in (-1, 1):
            peers = self.billed_pair(0, fee=665600 + delta)
            self.check_usage(peers)
            self.assertIn("unreconciled settlement change", peers["candidate"]["missing"])

    def test_usage_windows_reject_backward_counters_and_missing_prior(self):
        for missing in (True, False):
            previous = self.billed_pair(0)
            peers = self.billed_pair(1, before=1)
            if missing:
                previous["candidate"]["stats"]["settlement"] = None
            else:
                # Total debit still agrees, but the cumulative overage went backwards.
                p = previous["candidate"]["stats"]["settlement"]
                p["journal_spent"] -= 1
                p["reserved_spent"] -= 1
                p["overage"] = 1
            self.check_usage(peers, previous)
            self.assertIn("unreconciled settlement change", peers["candidate"]["missing"])

    def test_usage_windows_handle_overage_and_unbilled_rejection(self):
        previous = self.billed_pair(0, on_time=2)
        current = self.billed_pair(1, before=2)
        p = current["candidate"]["stats"]["settlement"]
        p["reserved_spent"] -= 5
        p["journal_spent"] -= 5
        p["overage"] = 5
        self.check_usage(current, previous, "pilot")
        self.assertEqual(current["candidate"]["missing"], [])
        self.assertEqual(current["candidate"]["stats"]["settlement_window"],
                         dict(captures=1, spent=665600, overage=5))
        refused = self.billed_pair(2, before=3, on_time=0)
        refused["candidate"]["stats"]["settlement"] = p.copy()
        self.check_usage(refused, current, "pilot")
        self.assertEqual(refused["candidate"]["missing"], [])
        self.assertEqual(refused["candidate"]["stats"]["settlement_window"],
                         dict(captures=0, spent=0, overage=0))

    def test_usage_windows_new_process_and_legacy_recording(self):
        previous = self.billed_pair(0, on_time=7)
        peers = self.billed_pair(0)
        for item in peers.values():
            window = item["stats"]["window"]
            window["open_ns"] += 200
            window["closed_ns"] += 200
        self.check_usage(peers, previous, "study")
        self.assertEqual(peers["candidate"]["missing"], [])
        self.assertEqual(peers["candidate"]["stats"]["settlement_window"]["captures"], 1)
        old = self.pair(0, 100)
        saved = deepcopy(old)
        validate_sessions(old, ARMS, {"mode": "pilot", "nodes": 1}, {})
        self.assertEqual(old, saved)

    def test_usage_windows_do_not_reprice_earlier_scenes(self):
        previous = self.billed_pair(0, scene="embeddings", fee=51200)
        current = self.billed_pair(1, scene="long", fee=7168000, warm=1)
        for arm in ("candidate", "laiai_base"):
            captured = current[arm]["stats"]["settlement"]
            for field in ("captured", "entries", "reserved_spent", "journal_spent",
                          "overage", "key_spent", "balance_spent"):
                captured[field] += previous[arm]["stats"]["settlement"][field]
        self.check_usage(current, previous)
        self.assertEqual(current["candidate"]["missing"], [])
        self.assertEqual(current["candidate"]["stats"]["settlement_window"]["spent"], 2 * 7168000)

    def test_usage_windows_unknown_observation(self):
        import run

        for version in ("", None, 1, "usage-delta-v2"):
            with self.assertRaisesRegex(ValueError, "unrecognized settlement observation"):
                run.pair_summary(None, {}, {}, {"settlement_observation": version}, {})


if __name__ == "__main__":
    unittest.main()
