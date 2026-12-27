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
