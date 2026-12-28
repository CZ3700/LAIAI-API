"""Offline checks. Pass the raw capture directory for full corruption tests."""
from collections import Counter
from contextlib import redirect_stdout
import csv
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile
import unittest
from unittest import mock

import join
import record
from test_host_encodings import events as encoding_fixture


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def read_json(path):
    return json.loads(path.read_bytes())


def table(raw):
    return list(csv.DictReader(io.StringIO(raw.decode()), delimiter="\t"))


class BundleTest(unittest.TestCase):
    """Use a copy of real sanitized inputs. No Go, services or model calls."""
    @classmethod
    def setUpClass(cls):
        cls.original = BUNDLE
        cls.commit = read_json(cls.original / "inventory/manifest.json")["candidate"]

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name) / "raw"
        self.out = Path(temp.name) / "report"
        self.root.mkdir()
        for name in ("inventory", "host", "creative", "google", "alibaba", "video"):
            shutil.copytree(self.original / name, self.root / name)

    def reject(self):
        with self.assertRaises((ValueError, OSError)):
            join.run(self.root, self.out, self.commit, False)
        self.assertFalse(self.out.exists())

    def edit(self, name, change):
        path = self.root / name
        original = path.read_bytes()
        item = read_json(path)
        change(item)
        path.write_text(json.dumps(item))
        return original

    def test_complete_then_detect_modified_exports(self):
        join.run(self.root, self.out, self.commit, False)
        join.run(self.root, self.out, self.commit, True)
        counts = read_json(self.out / "summary.json")
        self.assertEqual(counts["references"], 162)
        self.assertEqual(counts["excluded"], 12)
        self.assertEqual(counts["tested"], 150)
        self.assertEqual(counts["variants"], 191)
        self.assertEqual(counts["transports"], {"gin": 764, "caddy": 764})
        self.assertEqual(counts["model_names"], 117)
        self.assertEqual(counts["unmapped_drivers"], 22)
        self.assertFalse(any(counts[k] for k in ("production", "real_vendor", "newapi_replay")))
        self.assertEqual(counts["parity"], "未判定")
        rows = table((self.out / "routes.tsv").read_bytes())
        self.assertEqual(len(rows), len(join.by_key(rows)))
        self.assertEqual(Counter(r["状态"] for r in rows), {"合成回放通过": 150, "不参与": 12})
        self.assertEqual(sum(int(r["样本数"]) for r in rows), 1528)
        self.assertEqual(len(table((self.out / "matrix.tsv").read_bytes())), 1528)
        self.assertEqual(len(table((self.out / "setup.tsv").read_bytes())), 76)
        gaps = table((self.out / "dimensions.tsv").read_bytes())
        self.assertEqual(Counter(r["维度"] for r in gaps),
                         {"drivers": 60, "plugins": 17, "models": 121, "host-protocols": 66})
        self.assertEqual({r["验收"] for r in gaps}, {"未测"})
        (self.out / "report.md").write_text("wrong")
        with self.assertRaises(ValueError):
            join.run(self.root, self.out, self.commit, True)

    def test_recorder_reproduces_original_suites_without_services(self):
        # Feed the real retained Go events through each collector's original run().
        for name in ("alibaba", "creative"):
            folder = self.root / name
            saved = read_json(folder / "summary.json")
            suite = join.module(name)
            answers = {("git", "rev-parse", "HEAD"): self.commit, ("git", "status", "--porcelain"): "",
                       ("go", "version"): saved["go"], ("caddy", "version"): saved["caddy"]}
            suite.subprocess = mock.Mock()
            suite.subprocess.check_output.side_effect = lambda args, **kw: answers[args]
            suite.subprocess.run.return_value = mock.Mock(returncode=0, stdout=(folder / "events.jsonl").read_bytes())
            dst = self.root / ("copy-" + name)
            modules = {"host": join.module("host"), name: suite}
            with mock.patch.object(record, "module", side_effect=modules.__getitem__), mock.patch.dict(
                    os.environ, {"LAIAI_PG_TEST_DSN": "postgres://127.0.0.1/offline"}):
                with redirect_stdout(io.StringIO()):
                    record.collect(name, self.root / "inventory", dst)
            self.assertEqual(suite.subprocess.run.call_args.args[0], saved["command"])
            for original in folder.iterdir():
                self.assertEqual((dst / original.name).read_bytes(), original.read_bytes())

    def test_mixed_metadata_and_missing_group(self):
        with self.assertRaises(ValueError):
            join.run(self.root, self.out, "f" * 40, False)
        for name, field, value in [
                ("inventory/manifest.json", "dirty", 0), ("host/summary.json", "candidate", "a" * 40),
                ("creative/summary.json", "inventory_candidate", "a" * 40),
                ("google/summary.json", "go", "go version go1.26.99 darwin/arm64"),
                ("alibaba/summary.json", "caddy", ""), ("alibaba/summary.json", "passed", 1),
                ("video/summary.json", "dirty", True), ("video/summary.json", "command", ["go", "test"]),
                ("creative/summary.json", "scope", "production"), ("google/summary.json", "cases", 96.0)]:
            with self.subTest(name=name, field=field):
                original = self.edit(name, lambda obj: obj.update({field: value}))
                self.reject()
                (self.root / name).write_bytes(original)
        shutil.rmtree(self.root / "video")
        self.reject()

    def test_even_rehashed_files_must_agree_with_original_observations(self):
        for suite, filename in [("host", "matrix.tsv"), ("creative", "routes.tsv"),
                                ("google", "setup.tsv"), ("alibaba", "setup.tsv"),
                                ("video", "matrix.tsv"), ("inventory", "plugins.tsv"),
                                ("inventory", "routes.tsv")]:
            with self.subTest(suite=suite, filename=filename):
                path = self.root / suite / filename
                body = path.read_bytes()
                lines = body.splitlines(keepends=True)
                lines[2] = lines[1]
                path.write_bytes(b"".join(lines))
                meta = suite + ("/manifest.json" if suite == "inventory" else "/summary.json")
                original = self.edit(meta, lambda obj: obj["files"].update({filename: digest(path)}))
                self.reject()
                (self.root / meta).write_bytes(original)
                path.write_bytes(body)

    def test_input_coverage_is_scoped_to_fixtures(self):
        join.run(self.root, self.out, self.commit, False)
        rows = table((self.out / "routes.tsv").read_bytes())
        host = [r for r in rows if r["分组"] == "host"]
        self.assertEqual(Counter(r["实测输入"] for r in host),
                         {"json": 18, "none": 8, "multipart": 3, "upgrade": 2})
        self.assertTrue(all(r["实测输入"] for r in rows if r["分组"]))
        self.assertTrue(all(not r["实测输入"] for r in rows if not r["分组"]))
        missing = {(r["公开路径"], r["实测输入"], r["未测输入"]) for r in rows if r["未测输入"]}
        self.assertEqual(missing, {("/v1/images/edits", "multipart", "json"), ("/v1/videos", "json", "multipart")})
        unknown = [r for r in rows if r["输入核对"] == "参考输入待确定"]
        self.assertEqual(len(unknown), 62)
        self.assertTrue(all(r["输入"] == "待逐个解码确认" for r in unknown))
        summary = read_json(self.out / "summary.json")["input_coverage"]
        self.assertEqual(summary["reference_unknown"], 62)
        self.assertEqual({(r["path"], r["input"]) for r in summary["untested"]},
                         {("/v1/images/edits", "json"), ("/v1/videos", "multipart")})
        gaps = table((self.out / "input-gaps.tsv").read_bytes())
        self.assertEqual(Counter(r["输入核对"] for r in gaps), {"部分输入未测": 2, "参考输入待确定": 62})

    def test_new_host_table_cannot_claim_a_second_input(self):
        runner = join.module("host")
        folder = self.root / "host"
        events = (folder / "events.jsonl").read_bytes()
        _, entries = runner.inventory(self.root / "inventory")
        matrix = runner.report([json.loads(line) for line in events.splitlines()])
        files, measured = runner.evidence(entries, matrix, events)
        routes = folder / "routes.tsv"
        routes.write_bytes(files["routes.tsv"])
        self.edit("host/summary.json", lambda summary: summary.update(measured))
        new_rows = table(routes.read_bytes())
        self.assertEqual(len(new_rows), 31)
        self.assertTrue(all(r["实测输入"] for r in new_rows))
        join.build(self.root, self.commit)
        edit = next(r for r in new_rows if r["公开路径"] == "/v1/images/edits")
        self.assertEqual(edit["实测输入"], "multipart")
        edit["实测输入"] = "json|multipart"
        routes.write_bytes(join.tsv(new_rows))
        self.edit("host/summary.json", lambda obj: obj["files"].update({"routes.tsv": digest(routes)}))
        self.reject()

    def test_extra_encodings_are_scoped_to_the_two_inputs(self):
        # Only this temporary copy uses unit fixtures. No services or external captures.
        extra = self.root / "fixture-encodings"
        tools = join.tool_versions(read_json(self.root / "host/summary.json"))
        join.export(extra, join.encoding_files(encoding_fixture(), self.commit, tools), False)
        baseline = join.build(self.root, self.commit)
        joined = join.build(self.root, self.commit, host_encodings=extra)
        for filename in ("matrix.tsv", "setup.tsv", "dimensions.tsv"):
            self.assertEqual(joined[filename], baseline[filename])
        summary = join.decode(joined["summary.json"])
        self.assertEqual((summary["cases"], summary["setup"]), (1528, 76))
        self.assertEqual(summary["host_encodings"]["transports"], {"gin": 9, "caddy": 9})
        self.assertEqual(len(table(joined["host-encodings.tsv"])), 18)
        self.assertEqual(len(table(joined["input-gaps.tsv"])), 62)
        self.assertEqual(summary["input_coverage"], dict(reference_unknown=62, untested=[]))
        self.assertEqual(sum(int(r["样本数"]) for r in table(joined["routes.tsv"])), 1528)
        self.assertIn("条件支持", joined["report.md"].decode())
        self.edit("fixture-encodings/summary.json", lambda info: info.update(candidate="f" * 40))
        with self.assertRaises(ValueError):
            join.run(self.root, self.out, self.commit, False, host_encodings=extra)
        self.assertFalse(self.out.exists())

    def test_rehashed_test_tree_changes(self):
        # Match the source collectors' formatting. Change only the test identity,
        # not any payload, table, status, count or transport.
        for suite, before, after in [
                ("host", "TestE05HostJSON/caddy//v1/completions/success", "TestE05HostJSON/caddy/not-registered"),
                ("host", "TestE05HostCatalog/success", None),
                ("host", "TestE05HostNative/no-binding-store", None),
                ("google", "TestE05GoogleTransportMatrix/google", None),
                ("video", "TestE05VideoTransportMatrix/gateway", "TestE05VideoTransportMatrix/renamed"),
                ("creative", "TestE05CreativeTransportMatrix/caddy", "TestE05CreativeTransportMatrix/renamed"),
                ("alibaba", "TestE05AlibabaTransportMatrix", None)]:
            with self.subTest(suite=suite, test=before):
                self.out = self.root.parent / before.replace("/", "-")
                path = self.root / suite / "events.jsonl"
                original = path.read_bytes()
                changed = []
                for line in original.splitlines(keepends=True):
                    if json.loads(line).get("Test") != before:
                        changed.append(line)
                    elif after:
                        changed.append(line.replace(before.encode(), after.encode()))
                path.write_bytes(b"".join(changed))
                self.assertNotEqual(original, path.read_bytes())
                summary = self.root / suite / "summary.json"
                prior = summary.read_bytes()
                if "events.jsonl" in read_json(summary)["files"]:
                    self.edit(suite + "/summary.json", lambda obj: obj["files"].update({"events.jsonl": digest(path)}))
                try:
                    self.reject()
                finally:
                    path.write_bytes(original)
                    summary.write_bytes(prior)

    def test_missing_host_auxiliary_pair_rejected_even_with_new_digest(self):
        path = self.root / "host/events.jsonl"
        lines = path.read_bytes().splitlines(keepends=True)
        path.write_bytes(b"".join(s for s in lines if b"no-binding-store" not in s))
        self.edit("host/summary.json", lambda obj: obj["files"].update({"events.jsonl": digest(path)}))
        self.reject()

    def test_corrupt_or_repeated_raw_sample(self):
        for suite in ("host", "creative", "google", "alibaba", "video"):
            path = self.root / suite / "events.jsonl"
            original = path.read_bytes()
            lines = original.splitlines(keepends=True)
            i = next(i for i, v in enumerate(lines) if json.loads(v)["Action"] == "output")
            for samples in (lines[:i] + lines[i+1:], lines[:i] + [lines[i]] + lines[i:]):
                with self.subTest(suite=suite, length=len(samples)):
                    path.write_bytes(b"".join(samples))
                    self.reject()
            path.write_bytes(original)


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("usage: python3 -B check_capture.py /path/to/capture")
    BUNDLE = Path(sys.argv.pop())
    unittest.main()
