import hashlib
import json
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

import verify


def ident(n, prefix="log"):
    return f"{prefix}_{n:026d}"


class SoakTests(unittest.TestCase):
    def test_wall_clock_cannot_be_promoted(self):
        self.assertFalse(verify.long_run("smoke", 90, 90100))
        self.assertFalse(verify.long_run("drill", 900, 900100))
        self.assertFalse(verify.long_run("drill", 3600, 3600100))
        for args in [("drill", 840, 840000), ("drill", 3601, 3601000),
                     ("24h", 90, 90000), ("72h", 259200, 259199999),
                     ("smoke", 90, 1000000)]:
            with self.subTest(args=args), self.assertRaises(ValueError):
                verify.long_run(*args)
        self.assertTrue(verify.long_run("24h", 86400, 86400100))
        self.assertTrue(verify.long_run("72h", 259200, 259200000))

    def test_threshold_and_trend_independent(self):
        self.assertFalse(verify.growth([100, 108, 96, 104, 103, 110])["review"])
        self.assertTrue(verify.growth([100, 108, 96, 104, 103, 111])["review"])
        self.assertTrue(verify.growth([100, 101, 102, 102, 103, 104])["review"])
        self.assertFalse(verify.growth([100] * 24)["review"])

    def test_hourly_means_and_missing_samples(self):
        rows = [dict(at_ms=2500 + i * 30000, heap_live=100 + i // 120,
                     goroutines=22, fd=12, leases=1) for i in range(24 * 120)]
        got = verify.resources(rows, 86400, True)
        self.assertEqual(got["heap_live"]["means"], list(range(100, 124)))
        self.assertTrue(got["heap_live"]["review"])
        for key in ("at_ms", "fd", "goroutines", "heap_live"):
            with self.subTest(key=key), self.assertRaises(ValueError):
                verify.resources([{**rows[0], key: 0}] + rows[1:], 86400, True)
        with self.assertRaises(ValueError):
            verify.resources(rows[:-1], 86400, True)

    def test_recovery_requires_observed_contention_and_parallelism(self):
        rows = []
        for i in range(18):
            cap = 1 if i in (4, 5, 9, 13, 14) else 2
            rows.append(dict(seq=i, limit=cap, peak=cap, waited=2-cap))
        self.assertEqual(len(verify.phases(rows)), 7)
        for key in ("peak", "waited", "limit"):
            with self.subTest(key=key), self.assertRaises(ValueError):
                verify.phases([{**r, key: 0} for r in rows])

    def test_drain_requires_every_counter(self):
        good = dict.fromkeys(verify.DRAIN, 0)
        verify.drained(good)
        for key in verify.DRAIN:
            with self.subTest(key=key), self.assertRaises(ValueError):
                verify.drained({**good, key: 1})
            with self.subTest(missing=key), self.assertRaises(ValueError):
                verify.drained({k: v for k, v in good.items() if k != key})

    def test_client_task_owner_and_download(self):
        client = dict(seq=0, at_ms=1, end_ms=1000, json=ident(1), sse=ident(2), ws=ident(3),
                      task=ident(4, "tsk"), task_request_id=ident(5, "tsk"), reads=2, foreign=404,
                      digest="2a2652c797902522179d4056058621e09a1622d7e6ff033f7bb3f25df1d34664")
        upstream = dict(seq=0, json=1, sse=1, ws=1, creates=1, polls=1, downloads=1, unexpected=0)
        expected = verify.actions([client], [upstream], [1, 2])
        self.assertEqual(expected[client["task"], 1][0], 1)
        for key in ("reads", "foreign", "digest", "json"):
            with self.subTest(key=key), self.assertRaises(ValueError):
                verify.actions([{**client, key: 0}], [upstream], [1, 2])
        for key in ("creates", "polls", "downloads", "ws"):
            with self.subTest(key=key), self.assertRaises(ValueError):
                verify.actions([client], [{**upstream, key: 2}], [1, 2])

    def test_load_wall_time_and_process_boundary(self):
        server = dict(mode="smoke", seconds=90, pid=22)
        load = dict(pid=23, elapsed_ms=90001, start_ms=100000, stop_ms=190001)
        self.assertFalse(verify.clocks(server, load, dict(elapsed_ms=90003)))
        for changed in [dict(pid=22), dict(stop_ms=200000), dict(stop_ms=105000),
                        dict(stop_ms=189999), dict(stop_ms=195000)]:
            with self.subTest(changed=changed), self.assertRaises(ValueError):
                verify.clocks(server, {**load, **changed}, dict(elapsed_ms=90003))
        with self.assertRaises(ValueError):
            verify.clocks(server, load, dict(elapsed_ms=89999))

    def test_outstanding_local_slots_block_drain(self):
        for key in ("dispatches_in_flight", "active", "queued"):
            with self.subTest(key=key), self.assertRaises(ValueError):
                verify.drained({**dict.fromkeys(verify.DRAIN, 0), key: 1})

    def test_exact_threshold_uses_hourly_totals(self):
        rows = [dict(at_ms=2500 + i * 30000, heap_live=100, goroutines=22,
                     fd=12, leases=1) for i in range(24 * 120)]
        # Hourly sums of 12010 and 13211 are exactly 10% apart. Comparing
        # rounded means misclassifies this non-monotonic series.
        rows[0]["heap_live"] += 10
        rows[-1]["heap_live"] += 1211
        self.assertFalse(verify.resources(rows, 86400, True)["heap_live"]["review"])
        rows[-1]["heap_live"] += 1
        self.assertTrue(verify.resources(rows, 86400, True)["heap_live"]["review"])

    def test_impossible_live_lease_counts(self):
        rows = [dict(at_ms=2500 + i * 5000, heap_live=100, goroutines=22,
                     fd=12, leases=1) for i in range(18)]
        for count in (True, 1.0, 13):
            with self.subTest(count=count), self.assertRaises(ValueError):
                verify.resources([{**rows[0], "leases": count}] + rows[1:], 90, False)


class EvidenceTests(unittest.TestCase):
    """A complete small round trip without a database or real waiting."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.manifest = dict(
            mode="smoke", seconds=90, pid=22, orgs=[1, 2], start="2026-12-27T07:23:41.878239Z",
            commit="a" * 40,
            dirty=False, go="go1.26.10", platform="darwin/arm64", procs=2,
            scope="test server + gateway + worker + recorder + sampler",
            capacity=dict(total=12, reserve_interactive=0, org=8, target=8, interactive=0, long=0,
                          media=4, poll=2, ws_connections=2, ws_responses=2, queue_ms=0,
                          shared=True, lease_ms=0, nodes=0, node=0))
        self.load = dict(start_ms=1798356221879, stop_ms=1798356311879, elapsed_ms=90000,
                         cycles=18, pid=23)
        self.drain = dict.fromkeys(verify.DRAIN, 0)
        self.drain.update(elapsed_ms=90003, tasks=9, runs=9, steps=9, artifacts=9,
                          logs=46, total_holds=63)
        self.client, self.upstream, self.attempts, self.samples = [], [], [], []
        for i in range(18):
            media = int(i % 2 == 0)
            cap = 1 if i in (4, 5, 9, 13, 14) else 2
            self.upstream.append(dict(seq=i, limit=cap, peak=cap, waited=2-cap, json=1, sse=1,
                                      ws=1, creates=media, polls=media, downloads=media, unexpected=0))
            self.samples.append(dict(at_ms=2500 + i * 5000, heap_live=100, goroutines=22, fd=12, leases=1))
            row = dict(seq=i, at_ms=5000*i, end_ms=5000*i + 1000, json=ident(2*i+1),
                       sse=ident(2*i+2), ws=ident(100))
            self.client.append(row)
            for key, org, op, model in [("json", 1, "chat", "test-model"), ("sse", 2, "chat", "test-model"),
                                        ("ws", 1, "turn", "gpt-realtime")]:
                self.attempts.append(dict(log_id=row[key], request_id=row[key], org_id=org, operation=op,
                                          stream=key != "json", model=model, remote=None,
                                          attempt=i+1 if key == "ws" else 1, attempts=18 if key == "ws" else 1,
                                          terminal="completed", delivery="delivered"))
            if media:
                digest = hashlib.sha256((f"synthetic/g4-{i:06d}\n" * 32).encode()).hexdigest()
                row.update(task=ident(i+1, "tsk"), task_request_id=ident(i+2, "tsk"),
                           digest=digest, reads=3, foreign=404)
                self.attempts.append(dict(log_id=row["task"], request_id=row["task_request_id"],
                                          org_id=1 + i//2 % 2, operation="task_create", stream=False,
                                          model="seedance-test", remote=f"remote-g4-{i:06d}", attempt=1,
                                          attempts=1, terminal="completed", delivery="available"))
        self.unexpected = {"count": 0, "samples": []}
        self.write()

    def write(self):
        for name in ("manifest", "load", "drain", "unexpected"):
            (self.root / (name + ".json")).write_text(json.dumps(getattr(self, name)))
        for name in ("client", "upstream", "samples", "attempts"):
            lines = "".join(json.dumps(row) + "\n" for row in getattr(self, name))
            (self.root / (name + ".jsonl")).write_text(lines)

    def reject(self, row, **changes):
        original = row.copy()
        try:
            row.update(changes)
            self.write()
            with self.assertRaises(ValueError, msg=changes):
                verify.verify(self.root, "a" * 40)
        finally:
            row.clear()
            row.update(original)

    def test_interrupted_driver_overrides_complete_looking_aggregates(self):
        (self.root / "failed.json").write_text('{"stage":"driver"}')
        with self.assertRaisesRegex(ValueError, "interrupted"):
            verify.verify(self.root, "a" * 40)

    def test_raw_digests_and_commit(self):
        result = verify.verify(self.root, "a" * 40)
        self.assertEqual(result["status"], "SHORT_ONLY")
        self.assertFalse(result["long_soak_passed"])
        self.assertEqual(result["commit"], self.manifest["commit"])
        self.assertEqual(result["sha256"], {
            p.name: hashlib.sha256(p.read_bytes()).hexdigest() for p in self.root.iterdir()})
        with self.assertRaises(ValueError):
            verify.verify(self.root, "c" * 40)

    def test_reject_activity_outside_cycle_snapshots(self):
        for change in (dict(count=1), dict(count=False), dict(samples=[{}]), dict(extra=0)):
            self.reject(self.unexpected, **change)
        (self.root / "unexpected.json").unlink()
        with self.assertRaises(FileNotFoundError):
            verify.verify(self.root, "a" * 40)

    def test_reject_manifest_drift(self):
        for key, value in [("dirty", True), ("dirty", 0), ("go", "go1.19"), ("platform", "x"),
                           ("scope", ""), ("procs", 1), ("commit", "0" * 40), ("commit", "b" * 40),
                           ("orgs", [True, 2]), ("orgs", [-1, 2]), ("start", "2026-12-27T07:23:42Z"),
                           ("start", "2026-12-27T07:23:30Z"), ("start", "garbage")]:
            with self.subTest(key=key, value=value):
                self.reject(self.manifest, **{key: value})
        for key, value in [("total", 11), ("shared", 1), ("poll", False)]:
            with self.subTest(key=key):
                self.reject(self.manifest["capacity"], **{key: value})

    def test_reject_wrong_models_ids_and_types(self):
        for index in range(4):
            with self.subTest(index=index):
                self.reject(self.attempts[index], model="wrong")
                self.reject(self.attempts[index], request_id=ident(888, "tsk"))
        for row, key, value in [
                (self.load, "cycles", 18.0), (self.load, "pid", True), (self.drain, "logs", 46.0),
                (self.attempts[0], "stream", 0), (self.attempts[0], "attempt", True),
                (self.attempts[0], "org_id", True), (self.attempts[3], "attempts", 1.0),
                (self.attempts[6], "attempt", 1), (self.client[0], "reads", 6),
                (self.client[1], "task", ident(55, "tsk")), (self.client[0], "reads", 2.0),
                (self.upstream[0], "json", True), (self.upstream[0], "peak", 2.0)]:
            with self.subTest(key=key, value=value):
                self.reject(row, **{key: value})

    def test_task_ids_must_be_distinct_even_across_roles(self):
        for key, pg, other in [("task", "log_id", "task_request_id"),
                               ("task_request_id", "request_id", "task")]:
            for value in ["tsk_short", "tsk_8" + "0" * 25, "tsk_0" + "i" * 25,
                          self.client[0][other], self.client[2][key], self.client[2][other]]:
                with self.subTest(key=key, value=value):
                    original = self.attempts[3][pg]
                    try:
                        self.attempts[3][pg] = value
                        self.reject(self.client[0], **{key: value})
                    finally:
                        self.attempts[3][pg] = original

    def test_cli_rechecks_raw_bytes_and_never_overwrites_summary(self):
        cmd = [sys.executable, "-I", "-B", verify.__file__, str(self.root), "--expected-commit", "a" * 40]
        subprocess.run(cmd + ["--record"], check=True, capture_output=True)
        subprocess.run(cmd, check=True, capture_output=True)
        self.assertNotEqual(subprocess.run(cmd + ["--record"], capture_output=True).returncode, 0)
        path = self.root / "client.jsonl"
        path.write_bytes(b" " + path.read_bytes())
        rejected = subprocess.run(cmd, capture_output=True)
        self.assertNotEqual(rejected.returncode, 0)
        self.assertIn(b"summary mismatch", rejected.stderr)

    def test_duplicate_fields_and_zero_revision(self):
        path = self.root / "manifest.json"
        path.write_bytes(b'{"dirty":true,' + path.read_bytes()[1:])
        with self.assertRaises(ValueError):
            verify.verify(self.root, "a" * 40)
        self.manifest["commit"] = "0" * 40
        self.write()
        with self.assertRaises(ValueError):
            verify.verify(self.root, "0" * 40)

    def test_reject_missing_task_request_id(self):
        del self.client[0]["task_request_id"]
        self.write()
        with self.assertRaises(ValueError):
            verify.verify(self.root, "a" * 40)
