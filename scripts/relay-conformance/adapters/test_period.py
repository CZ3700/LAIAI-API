import copy
import hashlib
import json
import tempfile
import unittest
from pathlib import Path

import period


def log_bytes():
    rows = []

    def event(action, name=None, output=None):
        row = dict(Package=period.PACKAGE, Action=action)
        if name:
            row["Test"] = name
        if output:
            row["Output"] = output
        rows.append(json.dumps(row) + "\n")

    event("start")
    for _ in range(4):
        event("run", period.TOP)
        for test in period.CHILDREN:
            event("run", test)
            if test == period.WORKER:
                for lane in (2, 1):
                    event("output", test, f"    extensions_test.go:392: adapter pair lane=org-{lane}"
                          " status=200 sse=true verdict=ok prefix=500\n")
            event("pass", test)
        event("pass", period.TOP)
    event("pass")
    return "".join(rows).encode()


class PeriodTests(unittest.TestCase):
    def setUp(self):
        self.raw = log_bytes()

    def test_complete(self):
        pairs = period.read_pairs(self.raw, 0)
        self.assertEqual([r["prefix"] for r in pairs], [[500, 500]] * 4)
        self.assertTrue(all(r["passed"] and r["complete"] == 2 for r in pairs))

    def test_incomplete_and_invalid_frames_remain_failures(self):
        data = [json.loads(line) for line in self.raw.splitlines()]
        for row in data:
            if "org-1" in row.get("Output", ""):
                row["Output"] = row["Output"].replace("ok prefix=500", "invalid prefix=427")
            if row.get("Test") in (period.WORKER, period.TOP) and row["Action"] == "pass":
                row["Action"] = "fail"
                if row["Test"] == period.TOP:
                    break
        data[-1]["Action"] = "fail"
        raw = b"\n".join(json.dumps(row).encode() for row in data)
        with self.assertRaises(ValueError):
            period.read_pairs(raw, 0)
        pairs = period.read_pairs(raw, 1)
        self.assertEqual([r["prefix"] for r in pairs], [[427, 500]] + [[500, 500]] * 3)
        self.assertFalse(pairs[0]["passed"])
        bad_end = period.read_pairs(raw.replace(b"invalid prefix=427", b"termination prefix=500"), 1)
        self.assertEqual(bad_end[0]["complete"], 1)
        with self.assertRaises(ValueError):
            period.read_pairs(raw.replace(b"invalid prefix=427", b"ok prefix=427"), 1)

    def test_inconsistent_receipts(self):
        for bad in (self.raw.replace(b"org-2", b"org-1", 1),
                    self.raw.replace(b"sse=true", b"sse=false", 1),
                    self.raw.replace(b"prefix=500", b"prefix=501", 1),
                    self.raw.replace(b"status=200", b"status=503", 1),
                    self.raw.replace(b'"pass"', b'"skip"', 1),
                    self.raw.replace(b'"pass"', b'"run"', 1),
                    self.raw.replace(b"prefix=500", b"prefix=500 extra", 1),
                    self.raw.replace(b"extensions_test", b"WARNING: DATA RACE", 1),
                    self.raw + self.raw, self.raw.rsplit(b"\n", 2)[0]):
            with self.assertRaises(ValueError):
                period.read_pairs(bad, 0)

    def test_manifest(self):
        plan = period.schedule()
        self.assertEqual(len(plan), 16)
        self.assertEqual(plan[:8], plan[:7:-1])
        with tempfile.TemporaryDirectory() as dest:
            folder = Path(dest)
            records = []
            for i, spec in enumerate(plan):
                # A distinct raw event stream is needed even for the same configuration.
                raw = self.raw.replace(b'"start"', f'"start", "Time":"{i}"'.encode(), 1)
                (folder / f"{i:02}.jsonl").write_bytes(raw)
                counters = dict(usage_usec=1, nr_periods=2, nr_throttled=0, throttled_usec=0)
                span = dict(usage_usec=51, nr_periods=4, nr_throttled=1, throttled_usec=8)
                records.append(dict(**spec, exit=0, before=counters, after=span,
                                    sha256=hashlib.sha256(raw).hexdigest()))
            result = period.verify(folder, records)
            self.assertTrue(result["passed"])
            self.assertEqual(len(result["groups"]), 8)
            for group in result["groups"].values():
                self.assertEqual((group["complete"], group["pairs"], group["throttled_usec"]), (16, 8, 16))
            for key, value in (("quota_us", 1), ("period_us", True), ("cpus", "2-5"),
                               ("sha256", "0" * 64), ("exit", 1)):
                changed = copy.deepcopy(records)
                changed[0][key] = value
                with self.assertRaises(ValueError):
                    period.verify(folder, changed)
            for bad in (records[:-1], records + records[:1], records[1:] + records[:1]):
                with self.assertRaises(ValueError):
                    period.verify(folder, bad)
            changed = copy.deepcopy(records)
            changed[0]["after"]["nr_periods"] = 1
            with self.assertRaises(ValueError):
                period.verify(folder, changed)
            (folder / "15.jsonl").write_bytes((folder / "00.jsonl").read_bytes())
            records[15]["sha256"] = records[0]["sha256"]
            with self.assertRaises(ValueError):
                period.verify(folder, records)
