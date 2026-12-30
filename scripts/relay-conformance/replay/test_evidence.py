"""Negative controls only. No test here writes rows to a study."""

from copy import deepcopy
import unittest
from evidence import collect, distribution, validate_pair


class Reconciliation(unittest.TestCase):
    def setUp(self):
        self.block = {
            "jobs": [{"ref": "r1", "at_ns": 0}, {"ref": "r2", "at_ns": 500000000}],
            "warm": [],
            "scene": "json",
            "seed": 17,
            "phase": "congested",
            "inject_ns": 1_000_000_000,
            "grace_ns": 500_000_000,
            "drain_ns": 30_000_000_000,
            "warm_ns": 0,
        }
        self.clients = [
            dict(
                ref=ref,
                started=True,
                written=1,
                status=status,
                valid=valid,
                claimed=valid,
                in_window=True,
                lag_ns=100,
                elapsed_ns=4000,
                first_ns=2000 if valid else 0,
                first_byte_ns=1000,
                terminal_ns=4000 if valid else 0,
                last_byte_ns=3500,
                headers_ns=900,
            )
            for ref, status, valid in (("r1", 200, True), ("r2", 429, False))
        ]
        self.nodes = [
            [
                dict(kind="config", max_sends=3, redis=True),
                dict(kind="summary", active=0, drops=0, settlement=dict(
                    keys=1, accounts=1, active=0, held=0, captured=3, entries=3,
                    reserved_spent=930, journal_spent=930, overage=70, key_spent=1000, balance_spent=1000,
                )),
                dict(kind="attempt_summary", drops=0),
                dict(
                    kind="budget",
                    marker="begin-0",
                    cooldown_ms=dict.fromkeys("ABCD", 0),
                    source="redis-tenths",
                    units=dict(A=19, B=9, C=100, D=0),
                ),
                dict(
                    kind="budget",
                    marker="end-0",
                    cooldown_ms=dict.fromkeys("ABCD", 0),
                    source="redis-tenths",
                    units=dict(A=20, B=0, C=100, D=0),
                ),
                dict(
                    kind="sample",
                    marker="begin-0",
                    cpu_ns=200,
                    total_alloc=2000,
                    allocs=20,
                    at_ns=0,
                    peak_rss=256,
                    fds=8,
                    goroutines=1,
                    peak=0,
                ),
                dict(
                    kind="sample",
                    marker="end-0",
                    cpu_ns=700,
                    total_alloc=3000,
                    allocs=30,
                    at_ns=100,
                    peak_rss=512,
                    fds=9,
                    goroutines=2,
                    peak=2,
                ),
                dict(
                    kind="ingress",
                    ref="r1",
                    request_id="log1",
                    status=200,
                    at_ns=2,
                    committed_ns=90,
                    end_ns=95,
                ),
                dict(
                    kind="ingress",
                    ref="r2",
                    request_id="log2",
                    status=429,
                    at_ns=2,
                    committed_ns=40,
                    end_ns=45,
                ),
                dict(
                    kind="transport",
                    ref="r1",
                    pool="A",
                    gets=1,
                    writes=0,
                    connect_errors=1,
                    post_commit=0,
                    at_ns=10,
                    status=0,
                    error=True,
                ),
                dict(
                    kind="transport",
                    ref="r1",
                    pool="B",
                    gets=1,
                    writes=1,
                    connect_errors=0,
                    post_commit=0,
                    at_ns=20,
                    status=200,
                    error=False,
                ),
                dict(
                    kind="attempt",
                    request_id="log1",
                    channel=1,
                    event=dict(attempt=1, committed=False, terminal="failed", released_us=1),
                ),
                dict(
                    kind="attempt",
                    request_id="log1",
                    channel=2,
                    event=dict(attempt=2, committed=True, terminal="completed", released_us=2),
                ),
                dict(kind="invocation", request_id="log1", success=True, attempts=2, channel=2),
            ]
        ]
        self.receipts = [
            dict(
                ref="r1",
                pool="B",
                input_ok=True,
                accepted=True,
                status=200,
                active=1,
                at_ns=10,
                end_ns=20,
                canceled=False,
            )
        ]

    def measure(self):
        return collect("candidate", self.block, 0, 1, self.clients, self.nodes, self.receipts, 25)

    def test_key_hold_and_credit_must_agree(self):
        summary = self.nodes[0][1]
        proof = summary.pop("settlement")
        self.assertIn("unreconciled key or credit usage", self.measure()["missing"])
        for k, v in proof.items():
            with self.subTest(field=k):
                summary["settlement"] = dict(proof, **{k: v + 1})
                self.assertIn("unreconciled key or credit usage", self.measure()["missing"])
                summary["settlement"] = dict(proof, **{k: float(v)})
                self.assertIn("unreconciled key or credit usage", self.measure()["missing"])
        summary["settlement"] = proof
        self.assertEqual(proof, self.measure()["stats"]["settlement"])
        summary["settlement"] = dict.fromkeys(proof, 0) | {"keys": 1, "accounts": 1}
        self.assertIn("unreconciled key or credit usage", self.measure()["missing"])

    def test_nodes_agree_after_drain(self):
        from evidence import reconcile_usage
        second = deepcopy(self.nodes[0])
        self.assertEqual(reconcile_usage(self.nodes), reconcile_usage([self.nodes[0], second]))
        second[1]["settlement"].update(key_spent=1001, balance_spent=1001, overage=71)
        self.assertIsNone(reconcile_usage([self.nodes[0], second]))
        second[1]["settlement"].update(key_spent=929, balance_spent=929, overage=-1)
        self.assertIsNone(reconcile_usage([second]))
        self.assertIsNone(reconcile_usage([self.nodes[0] + self.nodes[0]]))

    def test_pools_and_rejection(self):
        data = self.measure()
        self.assertEqual(data["missing"], [])
        row = data["row"]
        self.assertEqual([row[k] for k in ("successes", "requests", "seconds", "p95_ms")], [1, 2, 1.5, 0.002])
        self.assertEqual(row["pools"], {"A": [1, 0, 1], "B": [0, 1, 0], "C": [0, 0, 10], "D": [0, 0, 0]})
        self.assertEqual(data["stats"]["rejected"], 1)
        self.assertEqual(distribution(range(1, 21), scale=1)["95"], 19)

    def test_no_imputed_zeros(self):
        for kind in (
            "transport",
            "sample",
            "budget",
            "attempt",
            "invocation",
            "summary",
            "ingress",
            "attempt_summary",
        ):
            with self.subTest(kind=kind):
                before = self.nodes
                self.nodes = [[v for v in before[0] if v["kind"] != kind]]
                self.assertTrue(self.measure()["missing"])
                self.nodes = before
        del self.nodes[0][3]["units"]["A"]
        self.assertIsNone(self.measure()["row"]["pools"])

    def test_hidden_dispatches(self):
        tr = next(x for x in self.nodes[0] if x["kind"] == "transport" and x["pool"] == "B")
        tr.update(gets=2, writes=2, post_commit=1)
        self.receipts.append(deepcopy(self.receipts[0]))
        data = self.measure()
        self.assertEqual(data["row"]["pools"]["B"], [0, 2, 0])
        for field in ("duplicate_effects", "post_commit_replays"):
            self.assertEqual(data["row"][field], 1)

    def test_false_success_and_bad_clock(self):
        self.clients[0].update(valid=False, claimed=False, error="truncated")
        self.assertEqual(self.measure()["row"]["false_successes"], 1)
        self.clients[0]["lag_ns"] = 30_000_000
        self.assertTrue(self.measure()["missing"])

    def test_late_and_missing(self):
        self.clients[0]["in_window"] = False
        data = self.measure()
        self.assertEqual(data["row"]["successes"], 0)
        self.assertEqual(data["row"]["false_successes"], 0)
        self.assertIsNone(data["row"]["p95_ms"])
        self.receipts.clear()
        self.assertTrue(self.measure()["missing"])

    def test_invalid_native_claims_and_cooldown_are_not_silent(self):
        copy = deepcopy(self.nodes[0][-1])
        copy["success"] = False
        self.nodes[0][-1] = copy
        self.assertTrue(self.measure()["missing"])
        copy["success"] = True
        del self.nodes[0][3]["cooldown_ms"]["A"]
        self.assertTrue(self.measure()["missing"])

    def test_accepted_then_lost_is_not_silently_success_free(self):
        self.clients[0].update(valid=False, claimed=False, error="truncated")
        self.nodes[0] = [e for e in self.nodes[0] if e["kind"] != "invocation"]
        self.assertTrue(self.measure()["missing"])

    def test_request_ids_are_unique(self):
        for e in self.nodes[0]:
            if e["kind"] == "ingress":
                e["request_id"] = "log1"
        self.assertIn("non-unique gateway request IDs", self.measure()["missing"])

    def test_no_contradictory_timestamps(self):
        self.clients[0]["first_byte_ns"] = 5000
        self.assertTrue(self.measure()["missing"])
        self.clients[0]["first_byte_ns"] = 1000
        self.clients[0]["elapsed_ns"] = 1_500_000_000
        self.assertTrue(self.measure()["missing"])

    def test_partial_evidence_retains_known_failures(self):
        self.clients[0].update(valid=False, claimed=False, error="truncated")
        self.clients[0]["lag_ns"] = 30_000_000
        observed = self.measure()
        self.assertIsNone(observed["row"]["false_successes"])
        self.assertEqual(observed["stats"]["observed_guard_lower_bounds"]["false_successes"], 1)
        self.assertEqual(observed["stats"]["lag_max_ms"], 30)
        self.assertEqual(observed["stats"]["lag_violations"], 1)

    def test_plan_disagreement(self):
        data = self.measure()
        peers = {arm: deepcopy(data) for arm in ("candidate", "new_api", "laiai_base")}
        for arm, item in peers.items():
            item["row"]["arm"] = arm
        peers["new_api"]["row"]["workload_id"] = "a" * 64
        self.assertRaises(ValueError, validate_pair, peers, {"profile": "tuned", "nodes": 1})


if __name__ == "__main__":
    unittest.main()


class PoolWindows(unittest.TestCase):
    def setUp(self):
        self.nodes = []
        for node in (1, 2):
            records = [dict(kind="config", sql_open=128)]
            for marker, n in (("pre", 7), ("begin", 11), ("end", 13)):
                values = dict(limit=128, opened=n, busy=node, idle=n-node, waits=node*n,
                              wait_ns=n*1000, idle_closed=n, idle_time_closed=7, lifetime_closed=0)
                records.append(dict(kind="primary_pool", node=f"node{node}", marker=f"{marker}-3", values=values))
            self.nodes.append(records)

    def test_separate_preheat_and_measurement(self):
        from evidence import capture_pools
        stats = {}
        self.assertEqual(capture_pools(self.nodes, 3, stats, True), [])
        a, b = stats["db_pools"]
        self.assertEqual(a["pre"]["idle"], 6)
        self.assertEqual(b["end"]["idle"], 11)
        self.assertEqual(a["warm"]["waits"], 4)
        self.assertEqual(b["measured"]["waits"], 4)
        self.assertEqual(b["warm"]["wait_ns"], 4000)
        self.assertEqual(a["measured"]["idle_closed"], 2)
        self.assertNotIn("opened", b["warm"])
        self.assertEqual(len(a["measured"]), 5)

    def test_each_node_needs_all_ordered_boundaries(self):
        from evidence import capture_pools
        a, b = self.nodes
        for j, bad in enumerate([[], [a, b[:-1]], [a[1:], b], [a + a[-1:], b],
                                 [b, a], [a, a], [a, b[::-1]], [a, b + b[:1]]]):
            with self.subTest(case=j):
                stats = {}
                self.assertTrue(capture_pools(bad, 3, stats, True))
                self.assertNotIn("db_pools", stats)
        self.assertTrue(capture_pools([a], 2, {}, True))
        self.assertFalse(capture_pools([a], 3, {}, True))

    def test_reject_invalid_values_even_if_other_node_advances(self):
        from evidence import capture_pools
        keys = list(self.nodes[1][2]["values"])
        edits = [(key, val) for key in keys for val in (None, True, -1, "1", 1.0, 2**63)]
        edits.extend([("limit", 127), ("idle", 1), ("busy", 0), ("opened", 129),
                      ("idle_time_closed", 6), ("wait_ns", 6999), ("waits", 13), ("other", 1)])
        for name, value in edits:
            with self.subTest(field=name, value=value):
                nodes, stats = deepcopy(self.nodes), {}
                nodes[1][2]["values"][name] = value
                self.assertTrue(capture_pools(nodes, 3, stats, True))
                self.assertNotIn("db_pools", stats)
        for stage in (1, 2, 3):
            nodes = deepcopy(self.nodes)
            del nodes[1][stage]["values"]["wait_ns"]
            self.assertTrue(capture_pools(nodes, 3, {}, True))
        nodes = deepcopy(self.nodes)
        nodes[0][3]["values"].update(opened=129, idle=128)
        self.assertTrue(capture_pools(nodes, 3, {}, True))

    def test_rolling_counter_continuity_excludes_gauges(self):
        from evidence import capture_pools, pools_continuous
        start, later = {}, {}
        self.assertFalse(capture_pools(self.nodes, 3, start, True))
        self.assertFalse(pools_continuous(start, {}))
        self.assertFalse(pools_continuous({}, start))
        self.assertFalse(pools_continuous(start, start))
        for node in self.nodes:
            for event in node[1:]:
                values = event["values"]
                values["waits"] += 50
                values["wait_ns"] += 6000
                values["idle_closed"] += 6
        self.assertFalse(capture_pools(self.nodes, 3, later, True))
        self.assertEqual(start["db_pools"][1]["end"]["waits"], 26)
        self.assertEqual(later["db_pools"][1]["pre"]["waits"], 64)
        self.assertTrue(pools_continuous(start, later))
        later["db_pools"][1]["pre"]["waits"] = 25
        self.assertFalse(pools_continuous(start, later))
        self.assertEqual(self.nodes[1][1]["values"]["waits"], 64)

    def test_legacy_no_inference_and_unknown_version(self):
        from evidence import capture_pools
        import run
        for version in (None, 1, "unknown"):
            with self.subTest(version=version), self.assertRaisesRegex(ValueError, "pool observation"):
                run.pair_summary(None, {}, {}, {"pool_observation": version}, {})
        stats = {}
        self.assertFalse(capture_pools([[dict(kind="config")]], 1, stats, False))
        self.assertNotIn("db_pools", stats)
        self.assertTrue(capture_pools(self.nodes, 3, stats, False))
        self.assertNotIn("db_pools", stats)


class DenialWindows(unittest.TestCase):
    def setUp(self):
        from evidence import check_runtime
        self.check = check_runtime
        reasons = (
            "chat_no_candidate dispatch_lease circuit_open circuit_unavailable grant_changed "
            "source_unavailable credential token_window request_window dispatch_budget "
            "pool_cooldown first_pool_unavailable retry_unavailable"
        )
        self.nodes = []
        for node in (2, 7):
            rows = []
            for marker, n in (("pre", 5), ("begin", 8), ("end", 9)):
                adaptive = dict(mode="active", chosen=n, plan_miss=0, shadow_compared=0,
                                shadow_different=0, dropped=0)
                reasons_now = dict.fromkeys(reasons.split(), 0)
                reasons_now["request_window"] = node * n
                rejected = dict(capacity_or_rate=0, unavailable=min(n, 8), other=0)
                rows.append(dict(kind="budget", marker=marker + "-2",
                                 metrics=dict(adaptive=adaptive, dispatch_denials=reasons_now,
                                              rejected=rejected)))
            self.nodes.append(rows)

    def test_denials_are_per_node_and_separate_from_client_errors(self):
        stats = {}
        self.assertEqual(self.check("candidate", self.nodes, 2, stats, denials=True), [])
        first, second = stats["denial_windows"]
        for row, weight in ((first, 2), (second, 7)):
            self.assertEqual(row["warm"]["dispatch_denials"]["request_window"], 3 * weight)
            self.assertEqual(row["measured"]["dispatch_denials"]["request_window"], weight)
            self.assertEqual(row["warm"]["rejected"]["unavailable"], 3)
            self.assertEqual(row["measured"]["rejected"]["unavailable"], 0)
            self.assertEqual(len(row["warm"]["dispatch_denials"]), 13)

    def test_incomplete_denial_evidence_is_never_zero_filled(self):
        first, last = self.nodes
        cases = [first[:-1], first[1:], first + first[:1], first[::-1]]
        for group, key in (("dispatch_denials", "request_window"), ("rejected", "unavailable")):
            for bad in (None, 1.25, True, -1, 2**63, "15", 0):
                edited = deepcopy(first)
                edited[1]["metrics"][group][key] = bad
                cases.append(edited)
            for position in range(3):
                edited = deepcopy(first)
                del edited[position]["metrics"][group][key]
                cases.append(edited)
            extra = deepcopy(first)
            extra[2]["metrics"][group]["unknown"] = 1
            cases.append(extra)
        for i, rows in enumerate(cases):
            with self.subTest(case=i):
                stats = {}
                issues = self.check("candidate", [last, rows], 2, stats, denials=True)
                self.assertIn("dispatch denial evidence incomplete", issues)
                self.assertNotIn("denial_windows", stats)

    def test_dispatch_observation_version_is_checked_before_collection(self):
        import run
        for version in (False, None, "other"):
            with self.subTest(version=version), self.assertRaisesRegex(ValueError, "dispatch observation"):
                run.pair_summary(None, {}, {}, {"dispatch_observation": version}, {})

    def test_historical_or_other_gateway_has_no_inferred_counts(self):
        for row in self.nodes[0]:
            del row["metrics"]["dispatch_denials"]
        for arm, required in (("candidate", False), ("laiai_base", True)):
            stats = {}
            self.assertFalse(self.check(arm, self.nodes, 2, stats, denials=required))
            self.assertNotIn("denial_windows", stats)
        self.assertTrue(self.check("candidate", self.nodes, 2, {}, denials=True))


class Attribution(unittest.TestCase):
    def test_injection_decomposition_keeps_late_offers(self):
        from evidence import arrival_breakdown
        first = dict(started=True, ref="a", ready_ns=-7000, wake_ns=27_000_000,
                     worker_ns=28_000_000, lag_ns=30_000_000)
        second = dict(started=True, ref="b", ready_ns=11_000_000, wake_ns=12_000_000,
                      worker_ns=12_000_000, lag_ns=12_000_000)
        missed = dict(started=False, ref="c")
        data = arrival_breakdown([first, second, missed], 25)
        self.assertEqual((3, 2, 1), (data["offered"], data["started"], len(data["late"])))
        self.assertEqual(data["late"][0], dict(ref="a", ready=0, sleep=27, worker=1, build=2, lag=30))
        self.assertEqual(data["ms"]["ready"]["95"], 11)
        for patch in (dict(ready_ns=29_000_000), dict(worker_ns=31_000_000), dict(wake_ns=-1),
                      dict(ready_ns=None), dict(lag_ns=True)):
            self.assertRaises(ValueError, arrival_breakdown, [dict(first, **patch)], 25)

    def test_newapi_consumption_is_not_delivery(self):
        from evidence import native_outcome
        entry = dict(status=2, stream=True, stream_status="ok", decision="request_completed",
                     response_status="", empty_failure=False)
        self.assertIs(native_outcome("new_api", entry), True)
        for patch in (dict(decision="stream_not_successful"), dict(stream_status="error"),
                      dict(empty_failure=True), dict(response_status="incomplete"), dict(status=5)):
            self.assertIs(native_outcome("new_api", {**entry, **patch}), False)
        self.assertIsNone(native_outcome("new_api", {**entry, "stream_status": ""}))
        self.assertIsNone(native_outcome("new_api", {"status": 2}))
        self.assertIsNone(native_outcome("new_api", {**entry, "status": 32}))
        self.assertIs(native_outcome("new_api", {**entry, "stream": False, "stream_status": ""}), True)
        self.assertIsNone(native_outcome("new_api", {**entry, "stream": False, "decision": ""}))

    def test_terminal_and_delivery_are_independent(self):
        case = Reconciliation()
        case.setUp()
        case.clients[0].update(valid=False, claimed=False, error="truncated")
        case.nodes[0][-1]["success"] = False
        attempt = case.nodes[0][-2]["event"]
        attempt["delivery"] = "failed"
        self.assertEqual(case.measure()["row"]["false_successes"], 0)
        attempt["delivery"] = "delivered"
        self.assertEqual(case.measure()["row"]["false_successes"], 1)

    def test_transmission_fault_matching(self):
        from evidence import fault_summary
        job = dict(ref="one", a_slow=True, a_reject=True, d_limited=True)
        rejected = dict(ref="one", pool="A", status=429, accepted=False, delay_ns=0,
                        active=1, input_ok=True, at_ns=0, end_ns=100, canceled=False)
        good = dict(rejected, pool="C", status=200, accepted=True, delay_ns=5000000, at_ns=200, end_ns=5000230)
        faults = dict(base_delay_ms=5, d_congested_concurrency=4, a_middle_third_extra_ms=800)
        counts, issues = fault_summary([job], [rejected, good], faults)
        self.assertEqual(issues, [])
        self.assertEqual(counts["a_rejected"], 1)
        self.assertEqual(counts["recovered_after_reject"], 1)
        self.assertTrue(fault_summary([job], [dict(good, pool="A")], faults)[1])
        self.assertTrue(fault_summary([job], [dict(good, pool="D", active=5)], faults)[1])
        self.assertTrue(fault_summary([job], [dict(good, end_ns=10)], faults)[1])

    def test_adaptive_mode_alone_is_not_a_decision(self):
        from evidence import check_runtime
        counters = dict(mode="active", chosen=1, plan_miss=5, shadow_compared=0, shadow_different=0, dropped=0)
        node = [dict(kind="budget", marker=marker, metrics=dict(adaptive=dict(counters, plan_miss=value)))
                for marker, value in (("begin-1", 5), ("end-1", 99))]
        stats = {}
        self.assertFalse(check_runtime("candidate", [node], 1, stats))
        self.assertEqual(stats["adaptive"][0]["chosen"], 0)
        self.assertEqual(stats["adaptive"][0]["plan_miss"], 94)
        self.assertTrue(check_runtime("candidate", [node[:1]], 1, {}))
        node[1]["metrics"]["adaptive"]["chosen"] = 0
        self.assertTrue(check_runtime("candidate", [node], 1, {}))

    def test_reference_monitor_must_run(self):
        from evidence import check_runtime
        samples = [dict(kind="monitor", marker=x + "-1", sample_age_ms=300) for x in ("pre", "begin", "end")]
        self.assertFalse(check_runtime("new_api", [samples], 1, {}))
        self.assertTrue(check_runtime("new_api", [samples, []], 1, {}))
        samples[0]["sample_age_ms"] = 31000
        self.assertTrue(check_runtime("new_api", [samples], 1, {}))
