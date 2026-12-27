import unittest

import verify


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
        client = dict(seq=0, at_ms=1, end_ms=1000, json="log_a", sse="log_b", ws="log_c",
                      task="tsk_d", reads=2, foreign=404,
                      digest="2a2652c797902522179d4056058621e09a1622d7e6ff033f7bb3f25df1d34664")
        upstream = dict(seq=0, json=1, sse=1, ws=1, creates=1, polls=1, downloads=1, unexpected=0)
        expected = verify.actions([client], [upstream], [1, 2])
        self.assertEqual(expected["tsk_d", 1][0], 1)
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
        for changed in [dict(pid=22), dict(stop_ms=200000), dict(stop_ms=105000)]:
            with self.subTest(changed=changed), self.assertRaises(ValueError):
                verify.clocks(server, {**load, **changed}, dict(elapsed_ms=90003))
        with self.assertRaises(ValueError):
            verify.clocks(server, load, dict(elapsed_ms=89999))

    def test_outstanding_local_slots_block_drain(self):
        for key in ("dispatches_in_flight", "active", "queued"):
            with self.subTest(key=key), self.assertRaises(ValueError):
                verify.drained({**dict.fromkeys(verify.DRAIN, 0), key: 1})
