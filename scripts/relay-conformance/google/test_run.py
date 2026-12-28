"""Guard against crediting partial Google or Vertex proof."""
import copy
import csv
import hashlib
import importlib.util
import io
import json
from pathlib import Path
import tempfile
import unittest


spec = importlib.util.spec_from_file_location("google_proof", Path(__file__).with_name("run.py"))
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class InventoryTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.folder = Path(tmp.name)
        self.rows = []
        for prefix in ("", "/google"):
            base = prefix + "/v1beta/models/:model"
            self.rows.append(("google", "POST", base, "predictLongRunning"))
            self.rows.append(("google", "GET", base + "/operations/:task_id", "operation"))
        for prefix in ("", "/vertex-ai"):
            for version in ("v1", "v1beta1"):
                path = prefix + "/" + version + "/projects/:project/locations/:location/publishers/google/models/:model"
                self.rows.append(("vertex-ai", "POST", path, "modelMethod"))
        self.write()

    def write(self):
        buf = io.StringIO()
        writer = csv.writer(buf, delimiter="\t")
        writer.writerow(("来源", "方法", "公开路径", "操作或处理器"))
        writer.writerows(self.rows)
        raw = buf.getvalue().encode()
        (self.folder / "routes.tsv").write_bytes(raw)
        manifest = {"reference": runner.PIN, "files": {"routes.tsv": hashlib.sha256(raw).hexdigest()}}
        (self.folder / "manifest.json").write_text(json.dumps(manifest))

    def test_expand_real_actions(self):
        _, rows, routes = runner.inventory(self.folder)
        self.assertEqual((len(rows), len(routes)), (8, 12))
        for suffix, count in ((":predictLongRunning", 6), (":fetchPredictOperation", 4), ("/operations/:task_id", 2)):
            self.assertEqual(sum(path.endswith(suffix) for _, path in routes), count)

    def test_drift_rejected_even_with_new_digest(self):
        for col, value in enumerate(("google", "GET", "/wrong/:model", "other")):
            with self.subTest(col=col), self.assertRaises(ValueError):
                old = self.rows[-1]
                self.rows[-1] = old[:col] + (value,) + old[col + 1:]
                self.write()
                self.rows[-1] = old
                runner.inventory(self.folder)
        self.rows[-1] = self.rows[-2]
        self.write()
        with self.assertRaises(ValueError):
            runner.inventory(self.folder)

    def test_pin_and_digest(self):
        for field in ("reference", "files"):
            self.write()
            manifest = self.folder / "manifest.json"
            data = json.loads(manifest.read_text())
            data[field] = "0" if field == "reference" else {"routes.tsv": "0"}
            manifest.write_text(json.dumps(data))
            with self.subTest(field=field), self.assertRaises(ValueError):
                runner.inventory(self.folder)


class ReportTest(unittest.TestCase):
    def setUp(self):
        self.events = []
        self.routes = {}

        def event(action, name="", row=None):
            item = {"Action": action, "Test": name, "Package": "github.com/laiai/laiai-next/core/internal/server"}
            if row:
                item["Output"] = "  proof_test.go:1: GOOGLE_MATRIX " + json.dumps(row)
            self.events.append(item)

        event("run", runner.TEST)
        for family in ("google", "vertex-ai"):
            parent = runner.TEST + "/" + family
            event("run", parent)
            vertex = family == "vertex-ai"
            base = ("/v1/projects/-/locations/global/publishers/google/models/" if vertex else "/v1beta/models/") + "seedance-test"
            submit = base + ":predictLongRunning"
            read = base + (":fetchPredictOperation" if vertex else "/operations/:task_id")
            for plane in ("gateway", "caddy"):
                name = parent + "/" + plane
                event("run", name)
                for path, cases in (
                        (submit, [("success", 200, "accepted", 1, 2 if vertex else 1, 0 if vertex else 1, 1, 0),
                                  ("unauthorized", 401, "missing_key", 0, 0, 0, 0, 0),
                                  ("unsupported", 400, "model_unavailable", 0, 0, 0, 0, 0),
                                  ("upstream_failure", 400, "submit_rejected", 1, 0, 0, 0, 1),
                                  ("setup", 200, "poll_failed", 1, 1, 0, 0, 1)]),
                        (read, [("success", 200, "stored_success", 0, 0, 0, 0, 0),
                                ("unauthorized", 401, "missing_key", 0, 0, 0, 0, 0),
                                ("unsupported", 404, "wrong_resource", 0, 0, 0, 0, 0),
                                ("upstream_failure", 200, "stored_failure", 0, 0, 0, 0, 0)])):
                    method = "GET" if path.endswith(":task_id") else "POST"
                    self.routes[method, path] = (family, path)
                    for case, http, result, sends, polls, reads, captured, released in cases:
                        event("output", name, dict(method=method, path=path, case=case, http=http, result=result,
                                                   submits=sends, polls=polls, reads=reads,
                                                   captured=captured, released=released))
                event("pass", name)
            event("pass", parent)
        event("pass", runner.TEST)
        event("pass")

    def test_complete_and_missing(self):
        rows, setup = runner.report(self.routes, self.events)
        self.assertEqual((len(rows), len(setup)), (32, 4))
        for i in range(len(self.events)):
            with self.subTest(missing=i), self.assertRaises(ValueError):
                runner.report(self.routes, self.events[:i] + self.events[i + 1:])

    def test_wrong_protocol_outcome_or_effects(self):
        for index, field, value in ((3, "polls", 2), (3, "reads", 0), (3, "captured", True),
                                    (4, "submits", 1), (5, "http", 404), (6, "released", 0),
                                    (7, "result", "submit_rejected"), (8, "polls", 1),
                                    (9, "method", "POST"), (10, "result", "stored_failure"),
                                    (11, "http", 500), (11, "released", 1)):
            events = copy.deepcopy(self.events)
            prefix, payload = events[index]["Output"].split(" GOOGLE_MATRIX ")
            row = json.loads(payload)
            self.assertNotEqual(str(row[field]), str(value))
            row[field] = value
            events[index]["Output"] = prefix + " GOOGLE_MATRIX " + json.dumps(row)
            with self.subTest(index=index, field=field), self.assertRaises(ValueError):
                runner.report(self.routes, events)

    def test_duplicate_skip_failure_wrong_family(self):
        for extra in (self.events[0], self.events[3], {"Action": "skip"}, {"Action": "fail"}):
            with self.assertRaises(ValueError):
                runner.report(self.routes, self.events + [extra])
        self.events[3]["Test"] = runner.TEST + "/vertex-ai/gateway"
        with self.assertRaises(ValueError):
            runner.report(self.routes, self.events)

    def test_unrelated_package_is_not_proof(self):
        self.events[-1]["Package"] = "unrelated"
        with self.assertRaises(ValueError):
            runner.report(self.routes, self.events)

    def test_recompute_detects_edited_table_or_summary(self):
        info = {"reference": runner.PIN, "candidate": "fixture", "files": {"routes.tsv": "test"}}
        entries = [{"来源": family, "公开路径": path, "方法": method}
                   for (method, path), (family, _) in self.routes.items()]
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            runner.write_results(folder, info, entries, self.routes, self.events, {"candidate": "test"})
            runner.verify(folder, info, entries, self.routes)
            for file in ("matrix.tsv", "setup.tsv", "routes.tsv", "summary.json"):
                path = folder / file
                raw = path.read_bytes()
                if file.endswith(".json"):
                    path.write_text(json.dumps(dict(json.loads(raw), cases=0)))
                else:
                    path.write_bytes(raw + b"extra")
                with self.subTest(file=file), self.assertRaises(ValueError):
                    runner.verify(folder, info, entries, self.routes)
                path.write_bytes(raw)


class LocalTest(unittest.TestCase):
    def test_pg_is_loopback_only(self):
        for host in ("localhost", "127.0.0.1", "[::1]"):
            runner.local_env("postgresql://" + host + "/testing")
        runner.local_env("postgres:///testing?host=/tmp/test-socket")
        for dsn in ("", "postgres://other.invalid/db", "postgres:///db?host=/tmp,elsewhere",
                    "postgres:///db?host=/tmp&host=other", "postgres://localhost/db?service=other",
                    "postgres://localhost/db?hostaddr=192.0.2.1"):
            with self.subTest(dsn=dsn), self.assertRaises(ValueError):
                runner.local_env(dsn)
