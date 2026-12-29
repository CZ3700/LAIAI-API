"""Reject incomplete or contradictory Alibaba evidence, including setup calls."""
import csv
import hashlib
import importlib.util
import json
from pathlib import Path
import tempfile
import unittest

spec = importlib.util.spec_from_file_location("alibaba_run", Path(__file__).with_name("run.py"))
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class ProofTest(unittest.TestCase):
    def setUp(self):
        self.routes = {("GET", "/ali/api/v1/tasks/:task_id"): "taskStatus",
                       ("POST", "/api/v1/services/aigc/image-generation/generation"): "createImageTask",
                       ("POST", "/alibaba/api/v1/services/aigc/image2video/video-synthesis"): "createVideoTask"}
        self.events = [{"Action": "run", "Test": runner.TEST}]
        for transport in ("gateway", "caddy"):
            name = runner.TEST + "/" + transport
            self.events.append({"Action": "run", "Test": name})
            for (method, path), operation in self.routes.items():
                cases = [("unauthorized", 401, "missing_key", 0, 0, 0, 0, 0)]
                if method == "GET":
                    cases.extend([("success", 200, "stored_SUCCEEDED", 0, 0, 0, 0, 0),
                                  ("unsupported", 404, "remote_id_hidden", 0, 0, 0, 0, 0),
                                  ("upstream_failure", 200, "stored_FAILED", 0, 0, 0, 0, 0)])
                else:
                    reads = 2 if operation == "createImageTask" else 1
                    cases.extend([("success", 200, "PENDING_to_SUCCEEDED", 1, 1, reads, 1, 0),
                                  ("unsupported", 422, "adapter_disabled", 0, 0, 0, 0, 0),
                                  ("upstream_failure", 400, "submit_rejected", 1, 0, 0, 0, 1),
                                  ("setup", 200, "poll_failed", 1, 1, 0, 0, 1)])
                for case, http, result, submits, polls, reads, captured, released in cases:
                    row = dict(method=method, path=path, case=case, http=http, result=result, submits=submits,
                               polls=polls, reads=reads, captured=captured, released=released)
                    self.events.append({"Action": "output", "Test": name,
                                        "Output": "  proof.go:1: ALIBABA " + json.dumps(row)})
            self.events.append({"Action": "pass", "Test": name})
        self.events.extend([{"Action": "pass", "Test": runner.TEST}, {"Action": "pass"}])

    def test_complete_coverage(self):
        matrix, setup = runner.report(self.routes, self.events)
        self.assertEqual((len(matrix), len(setup)), (24, 4))
        self.assertEqual({r["transport"] for r in matrix}, {"gin", "caddy"})
        self.assertTrue(all(r["reference"] == r["path"] for r in matrix))
        for i in range(len(self.events)):
            with self.subTest(missing=i), self.assertRaises(ValueError):
                runner.report(self.routes, self.events[:i] + self.events[i + 1:])

    def test_duplicate_skipped_or_failed(self):
        for event in (self.events[2], self.events[0], {"Action": "skip"}, {"Action": "fail"}):
            with self.subTest(event=event), self.assertRaises(ValueError):
                runner.report(self.routes, self.events + [event])

    def test_evidence_contradictions(self):
        for i, event in enumerate(self.events):
            if event["Action"] != "output":
                continue
            prefix, payload = event["Output"].split(" ALIBABA ")
            row = json.loads(payload)
            changes = {"method": "HEAD", "path": "/other", "case": "unknown", "result": "unknown",
                       "http": 503, "submits": True, "polls": 1 - row["polls"], "reads": row["reads"] + 1,
                       "captured": 1 - row["captured"], "released": 1 - row["released"], "extra": "field"}
            for k, v in changes.items():
                replacement = dict(event, Output=prefix + " ALIBABA " + json.dumps({**row, k: v}))
                with self.subTest(i=i, field=k), self.assertRaises(ValueError):
                    runner.report(self.routes, self.events[:i] + [replacement] + self.events[i + 1:])

    def test_verified_inventory(self):
        with tempfile.TemporaryDirectory() as folder:
            root = Path(folder)
            table = root / "routes.tsv"
            rows = []
            for prefix in ("", "/ali", "/alibaba"):
                base = prefix + "/api/v1/"
                rows.append(["alibaba", "GET", base + "tasks/:task_id", "taskStatus"])
                for path in ("image-generation/generation", "text2image/image-synthesis", "image2image/image-synthesis",
                             "multimodal-generation/generation", "image2video/video-synthesis", "video-generation/video-synthesis"):
                    kind = "createVideoTask" if "video" in path else "createImageTask"
                    rows.append(["alibaba", "POST", base + "services/aigc/" + path, kind])

            def write(items):
                with table.open("w", encoding="utf-8", newline="") as dst:
                    writer = csv.writer(dst, delimiter="\t")
                    writer.writerow(["来源", "方法", "公开路径", "操作或处理器"])
                    writer.writerows(items)
                metadata = {"reference": runner.PIN, "files": {"routes.tsv": hashlib.sha256(table.read_bytes()).hexdigest()}}
                (root / "manifest.json").write_text(json.dumps(metadata), encoding="utf-8")

            write(rows)
            self.assertEqual(len(runner.inventory(root)[2]), 21)
            table.write_text("", encoding="utf-8")
            with self.assertRaises(ValueError):
                runner.inventory(root)
            for broken in (rows[:-1], rows[:-1] + [rows[0]], rows[:-1] + [[*rows[-1][:3], "createImageTask"]]):
                write(broken)
                with self.assertRaises(ValueError):
                    runner.inventory(root)
