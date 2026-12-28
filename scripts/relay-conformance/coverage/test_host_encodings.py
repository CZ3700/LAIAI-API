"""Alternate wire formats are additional observations, outside the host matrix."""
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

import host_encodings
import join

COMMIT = "a" * 40
TOOLS = dict(go="go version go1.26.10 darwin/arm64", caddy="v2.11.9")
PHOTO = "TestE05ImageEditsJSON"
VIDEO = "TestE05VideoCreateMultipart"
IMAGE_PATH = "/v1/images/edits"
VIDEO_PATH = "/v1/videos"


def events():
    rows = []

    def status(action, name=None, **extra):
        event = dict(Action=action, Package=join.PACKAGE)
        if name:
            event["Test"] = name
        rows.append(dict(event, **extra))

    def observation(name, path, kind, scenario, code, result, posts=0, polls=0, lookup=0, released=0):
        plane = "gin" if name.endswith("/gateway") else "caddy"
        row = dict(transport=plane, method="POST", reference=path, input=kind, case=scenario, http=code,
                   result=result, submits=posts, polls=polls, lookup_http=lookup, captured=posts-released, released=released)
        status("output", name, Output=" HOST_ENCODING " + json.dumps(row))

    status("run", PHOTO)
    for boundary in ("gateway", "caddy"):
        test = PHOTO + "/" + boundary
        status("run", test)
        observation(test, IMAGE_PATH, "json", "missing-image", 400, "no_dispatch")
        observation(test, IMAGE_PATH, "json", "unauthorized", 401, "no_dispatch")
        observation(test, IMAGE_PATH, "json", "unsupported", 503, "no_dispatch")
        observation(test, IMAGE_PATH, "json", "success", 200, "decoded", 1)
        observation(test, IMAGE_PATH, "json", "upstream_failure", 502, "invalid_upstream", 1, released=1)
        status("pass", test)
    status("pass", PHOTO)
    status("run", VIDEO)
    for scenario in ("no-capability", "granted"):
        parent = VIDEO + "/" + scenario
        status("run", parent)
        for boundary in ("gateway", "caddy"):
            test = parent + "/" + boundary
            status("run", test)
            if scenario == "granted":
                observation(test, VIDEO_PATH, "multipart", "unauthorized", 401, "no_dispatch")
                observation(test, VIDEO_PATH, "multipart", scenario, 202, "succeeded", 1, 1, 200)
                observation(test, VIDEO_PATH, "multipart", "upstream_failure", 400, "rejected", 1, released=1)
            else:
                observation(test, VIDEO_PATH, "multipart", scenario, 422, "no_dispatch")
            status("pass", test)
        status("pass", parent)
    status("pass", VIDEO)
    status("pass")
    return b"".join((json.dumps(row) + "\n").encode() for row in rows)


def routes():
    return [dict(来源="host", 方法="POST", 公开路径=path, 输入="json|multipart", 分组="host",
                 实测输入=kind, 未测输入=missing, 输入核对="部分输入未测", 样本数="8")
            for path, kind, missing in [(IMAGE_PATH, "multipart", "json"), (VIDEO_PATH, "json", "multipart")]]


class HostEncodings(unittest.TestCase):
    def test_joins_only_to_corresponding_missing_host_inputs(self):
        for name, value in (("来源", "vendor"), ("分组", "video"), ("方法", "GET"), ("公开路径", "/v1/edits"),
                            ("输入", "json"), ("实测输入", "json"), ("未测输入", "multipart"), ("输入核对", "不参与"),
                            ("样本数", "12")):
            rows = routes()
            rows[0][name] = value
            with self.subTest(field=name), self.assertRaises(ValueError):
                join.match_encodings(rows)
        for invalid in [routes()[1:], routes() + routes(), routes() + [dict(routes()[1], 公开路径="/extra")]]:
            with self.assertRaises(ValueError):
                join.match_encodings(invalid)
        rows = routes()
        join.match_encodings(rows)
        self.assertEqual([r["样本数"] for r in rows], ["8", "8"])
        self.assertEqual({r["实测输入"] for r in rows}, {"json|multipart"})
        self.assertIn("条件", rows[1]["输入核对"])
        for row, main in zip(rows, ("multipart", "json")):
            self.assertIn("主矩阵仅 " + main, row["依据"])
            self.assertIn("host-encodings.tsv", row["依据"])
        gaps, counts = join.input_gaps(rows)
        self.assertEqual(counts, dict(reference_unknown=0, untested=[]))
        self.assertEqual(join.tsv(gaps, join.GAP_FIELDS),
                         "来源\t方法\t公开路径\t输入\t实测输入\t未测输入\t输入核对\n".encode())

    def test_proof_and_strict_observation_validation(self):
        raw = events()
        files = join.encoding_files(raw, COMMIT, TOOLS)
        rows = join.read_table(files["host-encodings.tsv"])
        self.assertEqual(len(rows), 18)
        self.assertEqual({r["transport"] for r in rows}, {"gin", "caddy"})
        self.assertEqual(sum(int(r["captured"]) for r in rows), 4)
        self.assertEqual(sum(int(r["released"]) for r in rows), 4)
        lines = raw.splitlines(keepends=True)
        for invalid in (lines[:-1], lines[:2] + lines[3:], lines[:3] + lines[2:],
                        [s for s in lines if b"/caddy" not in s],
                        [s for s in lines if join.decode(s).get("Test") != VIDEO + "/granted"],
                        lines[:2] + lines[7:8] + lines[2:7] + lines[8:],
                        [s for s in lines if b"unauthorized" not in s],
                        [s for s in lines if b"upstream_failure" not in s]):
            with self.assertRaises(ValueError):
                join.encoding_files(b"".join(invalid), COMMIT, TOOLS)
        for before, after in (("gateway", "renamed"), ('"run"', '"skip"'), ("no-capability", "granted"),
                              ('"run"', '"run", "Time": "unfiltered"'),
                              (join.PACKAGE, "other"), ("HOST_ENCODING", "HOST_CASE"), ("gin", "caddy"),
                              ("missing-image", "success"), ("POST", "GET"), (IMAGE_PATH, VIDEO_PATH),
                              ("multipart", "json"), ("no_dispatch", "succeeded"), ("400", "401"),
                              ("unauthorized", "unsupported"), ("invalid_upstream", "decoded"),
                              ('released\\": 1', 'released\\": 0'), ('http\\": 502', 'http\\": 200'),
                              ("202", "200"), ('polls\\": 1', 'polls\\": true'),
                              ('submits\\": 1', 'submits\\": 1.0'), ('lookup_http\\": 200', 'lookup_http\\": 0'),
                              ('captured\\": 0', 'captured\\": 1'), ('released\\": 0', 'released\\": 1'),
                              ('http\\": 400', 'http\\": 400, \\"http\\": 400')):
            changed = raw.replace(before.encode(), after.encode(), 1)
            self.assertNotEqual(raw, changed, before)
            with self.subTest(before=before), self.assertRaises(ValueError):
                join.encoding_files(changed, COMMIT, TOOLS)

    def test_recompute_every_export_bound_to_candidate_and_tools(self):
        files = join.encoding_files(events(), COMMIT, TOOLS)
        with tempfile.TemporaryDirectory() as temp:
            folder = Path(temp)
            for name, data in files.items():
                (folder / name).write_bytes(data)
            join.verify_encodings(folder, COMMIT, TOOLS)
            for revision, tools in [("b" * 40, TOOLS), (COMMIT, dict(TOOLS, caddy="v2.9.9"))]:
                with self.assertRaises(ValueError):
                    join.verify_encodings(folder, revision, tools)
            for field, value in [("dirty", True), ("dirty", 0), ("command", ["go", "test"]),
                                 ("cases", 18.0), ("reference", COMMIT), ("caddy_enabled", False)]:
                meta = join.decode(files["summary.json"])
                meta[field] = value
                (folder / "summary.json").write_bytes(join.json_bytes(meta))
                with self.subTest(field=field), self.assertRaises(ValueError):
                    join.verify_encodings(folder, COMMIT)
            for filename in ("events.jsonl", "host-encodings.tsv"):
                meta = join.decode(files["summary.json"])
                changed = files[filename].replace(b"granted", b"disabled", 1)
                meta["files"][filename] = join.digest(changed)
                (folder / filename).write_bytes(changed)
                (folder / "summary.json").write_bytes(join.json_bytes(meta))
                with self.subTest(file=filename), self.assertRaises(ValueError):
                    join.verify_encodings(folder, COMMIT)
                (folder / filename).write_bytes(files[filename])
            (folder / "summary.json").write_bytes(files["summary.json"])
            (folder / "extra").touch()
            with self.assertRaises(ValueError):
                join.verify_encodings(folder, COMMIT)

    def test_collection_rejects_dirty_or_changed_candidate_and_disabled_proxy(self):
        versions = {("go", "version"): TOOLS["go"], ("caddy", "version"): TOOLS["caddy"]}

        def capture(heads, statuses):
            def check(args, **kwargs):
                if args[0] != "git":
                    return versions[tuple(args)]
                return heads.pop(0) if args[1] == "rev-parse" else statuses.pop(0)

            with mock.patch.object(host_encodings.subprocess, "check_output", side_effect=check), \
                    mock.patch.object(host_encodings.subprocess, "run",
                                      return_value=mock.Mock(stdout=events(), returncode=0)):
                return host_encodings.collect(COMMIT)

        with mock.patch.dict(os.environ, {"LAIAI_PG_TEST_DSN": "postgres://127.0.0.1/offline"}):
            self.assertEqual(capture([COMMIT, COMMIT], ["", ""]), join.encoding_files(events(), COMMIT, TOOLS))
            for heads, statuses in [([COMMIT], ["?? file"]), ([COMMIT, COMMIT], ["", "M file"]),
                                    (["f" * 40], [""]), ([COMMIT, "f" * 40], ["", ""])]:
                with self.assertRaises(ValueError):
                    capture(heads, statuses)
            runner = join.module("host")
            runner.local_env = lambda: {"LAIAI_TEST_CADDY": "0"}
            with mock.patch.object(join, "module", return_value=runner), self.assertRaises(ValueError):
                capture([COMMIT, COMMIT], ["", ""])

    def test_two_supplements_leave_only_the_gap_header(self):
        registry = join.module("formats").definitions()
        plugins = [dict(来源=vendor, 方法="POST", 公开路径=path, 输入="待逐个解码确认", 实测输入="json",
                        未测输入="", 输入核对="参考输入待确定") for vendor, path, _ in registry]
        rows = [*routes(), *plugins]
        self.assertEqual(len(join.input_gaps(rows)[0]), 64)
        join.match_encodings(rows)
        self.assertEqual(join.input_gaps(rows)[0], plugins)
        join.match_formats(rows, registry)
        self.assertEqual(join.tsv(join.input_gaps(rows)[0], join.GAP_FIELDS).count(b"\n"), 1)


if __name__ == "__main__":
    unittest.main()
