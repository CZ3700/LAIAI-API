import io
import json
import unittest
from collections import Counter

import client
import verify


class HotspotTest(unittest.TestCase):
    def test_fixed_schedule(self):
        rows = client.schedule("full")
        for phase, size in (("steady", 600), ("burst", 1800), ("recovery1", 200)):
            part = [r for r in rows if r["phase"] == phase]
            self.assertEqual(Counter(r["org"] for r in part),
                             {"A": size * 8 // 10, "B": size // 10, "C": size // 10})
            self.assertEqual(sum(r["slow"] for r in part), size // 10)
        with self.assertRaises(ValueError):
            client.schedule("short")

    def test_wire(self):
        def event(delta, finish=None):
            record = {"choices": [{"index": 0, "delta": delta, "finish_reason": finish}]}
            return b"data: " + json.dumps(record).encode() + b"\n\n"

        frames = [event({"content": f"42/{i}:" + "x" * 8192}) for i in range(16)]
        stop = event({}, "stop")
        done = b"data: [DONE]\n\n"
        body = b"".join(frames)
        good = body + stop + done
        row = {}
        client.parse_stream(io.BytesIO(good), row, 0, False)
        self.assertEqual(row["digest"], verify.payload_digest(42))
        self.assertNotEqual(row["digest"], verify.payload_digest(43))
        for bad in (body, body + stop, good + done, body + done, stop + done, body + frames[0] + stop + done):
            with self.assertRaises(ValueError):
                client.parse_stream(io.BytesIO(bad), {}, 0, False)

    def test_per_org_thresholds_and_sustained_recovery(self):
        def sample(phase, org, p95):
            return {"phase": phase, "org": org, "due_us": 0, "end_us": p95,
                    "status": 200, "slow": False}

        rows = [sample(phase, org, 100) for org in "ABC" for phase in
                ("control", "steady", "burst", "recovery1", "recovery2")]
        windows = [("recovery1", 10), ("recovery2", 20)]
        rows[8]["end_us"] = 111
        result = verify.latency(rows, windows)
        self.assertEqual(result["recovered_s"], 20)
        rows[7]["end_us"] = 110
        self.assertEqual(verify.latency(rows, windows)["violations"], [])
        rows[7]["end_us"] = 111
        self.assertIn("B/burst", verify.latency(rows, windows)["violations"])
        rows[9]["end_us"] = 111
        self.assertIsNone(verify.latency(rows, windows)["recovered_s"])

    def test_backpressure_and_delivery_integrity(self):
        row = dict(id=1, status=200, frames=16, digest=verify.payload_digest(1), slow=True,
                   header_us=210000, first_us=210100, end_us=740000, start_us=100)
        attempt = dict(attempt=1, status_code=200, terminal="completed", delivery="delivered",
                       error_family="", first_content_us=209000, last_write_us=302000,
                       released_us=305000, org_id=5, channel_id=8)
        verify.delivery(row, attempt, 5, 8)
        for field, value in (("status_code", 429), ("org_id", 2), ("delivery", "failed"),
                             ("attempt", 2), ("released_us", 0), ("error_family", "client")):
            with self.assertRaises(ValueError):
                verify.delivery(row, {**attempt, field: value}, 5, 8)
        for field, value in (("end_us", 220000), ("digest", "bad"), ("frames", 15)):
            with self.assertRaises(ValueError):
                verify.delivery({**row, field: value}, attempt, 5, 8)

    def test_no_leak_or_false_health(self):
        health = dict(leases=0, holds=0, peak=9, hot_peak=7,
                      probes=[{"/readyz": 200, "/healthz": 200}] * 2,
                      circuit=dict(source="redis", is_demoted=False, is_melted=False,
                                   consecutive_failures=0, probing=False, remaining_seconds=0))
        verify.drained(health)
        with self.assertRaises(ValueError):
            verify.drained({**health, "probes": health["probes"][:1]})
        for field, value in (("leases", 1), ("holds", 1), ("hot_peak", 8), ("peak", 0)):
            with self.assertRaises(ValueError):
                verify.drained({**health, field: value})
        for field, value in (("consecutive_failures", 1), ("source", "unknown"),
                             ("is_melted", True), ("probing", True)):
            with self.assertRaises(ValueError):
                verify.drained({**health, "circuit": {**health["circuit"], field: value}})

    def test_rejection_eligibility(self):
        row = dict(status=429, org="A", phase="burst", retry_s=1, end_us=5000, due_us=0)
        verify.rejection(row)
        for field, value in (("org", "B"), ("phase", "steady"), ("retry_s", 0),
                             ("status", 503), ("end_us", 250001)):
            with self.assertRaises(ValueError):
                verify.rejection({**row, field: value})

    def test_local_rejection_requires_no_supplier_and_zero_cost(self):
        log = dict(attempts=0, status="no_channel", channel_id=0, status_code=429, upstream_error_code="",
                   zero_cost=True, released=True, no_debit=True)
        verify.unbilled(log)
        for field, value in (("channel_id", 1), ("channel_id", False), ("status", "upstream_error"),
                             ("attempts", 1), ("status", "success"), ("status_code", 503),
                             ("upstream_error_code", "rate_limit"), ("zero_cost", False),
                             ("released", False), ("no_debit", False)):
            with self.assertRaises(ValueError):
                verify.unbilled({**log, field: value})

    def test_nearest_rank(self):
        self.assertEqual(verify.p95(list(range(1, 21))), 19)
        self.assertEqual(verify.p95(list(range(1, 22))), 20)


if __name__ == "__main__":
    unittest.main()
