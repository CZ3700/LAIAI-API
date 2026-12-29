"""The matrix must distinguish refusals, failed polls and stored results."""
import importlib.util
import json
from pathlib import Path
import unittest


spec = importlib.util.spec_from_file_location("video_run", Path(__file__).with_name("run.py"))
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


def observation(plane, method, path, case, status, result, submits=0, polls=0, reads=0, captured=0, released=0):
    row = dict(method=method, path=path, case=case, http=status, result=result, submits=submits,
               polls=polls, reads=reads, captured=captured, released=released)
    return {"Action": "output", "Test": plane, "Output": "proof_test.go:1: VIDEO " + json.dumps(row)}


class VideoProof(unittest.TestCase):
    def setUp(self):
        submit = "/v1/video_generation"
        query = "/v1/files/retrieve"
        self.routes = {("POST", submit), ("GET", query)}
        self.events = [{"Action": "run", "Test": runner.TEST}]
        for transport in ("gateway", "caddy"):
            plane = runner.TEST + "/" + transport
            self.events.append({"Action": "run", "Test": plane})
            self.events.extend([
                observation(plane, "POST", submit, "success", 200, "accepted", 1, 1, 2, 1),
                observation(plane, "POST", submit, "unauthorized", 401, "missing_key"),
                observation(plane, "POST", submit, "unsupported", 422, "adapter_disabled"),
                observation(plane, "POST", submit, "upstream_failure", 400, "submit_rejected", 1, released=1),
                observation(plane, "POST", submit, "setup", 200, "poll_failed", 1, 1, released=1),
                observation(plane, "GET", query, "success", 200, "stored_file"),
                observation(plane, "GET", query, "unauthorized", 401, "missing_key"),
                observation(plane, "GET", query, "unsupported", 404, "wrong_provider"),
                observation(plane, "GET", query, "upstream_failure", 404, "stored_failure_no_file"),
            ])
            self.events.append({"Action": "pass", "Test": plane})
        self.events.extend([{"Action": "pass", "Test": runner.TEST}, {"Action": "pass"}])
        for event in self.events:
            event["Package"] = runner.PACKAGE

    def test_every_sample_and_test_required(self):
        rows, setup = runner.report(self.routes, self.events)
        self.assertEqual((len(rows), len(setup)), (16, 2))
        for i in range(len(self.events)):
            with self.subTest(missing=i), self.assertRaises(ValueError):
                runner.report(self.routes, self.events[:i] + self.events[i + 1:])

    def test_duplicate_skip_failure(self):
        for extra in [self.events[1], self.events[2], {"Action": "skip", "Package": runner.PACKAGE},
                      {"Action": "fail", "Package": runner.PACKAGE}]:
            with self.subTest(extra=extra), self.assertRaises(ValueError):
                runner.report(self.routes, self.events + [extra])

    def test_semantics_and_effects(self):
        for index, k, value in [(2, "reads", 1), (2, "captured", True), (2, "http", 202),
                                 (3, "submits", 1), (4, "released", 1), (5, "polls", 1),
                                 (6, "result", "submit_rejected"), (7, "reads", 1),
                                 (8, "http", 200), (9, "path", "/other"), (10, "http", 200)]:
            events = self.events.copy()
            prefix, data = events[index]["Output"].split(" VIDEO ")
            row = json.loads(data)
            row[k] = value
            events[index] = dict(events[index], Output=prefix + " VIDEO " + json.dumps(row))
            with self.subTest(index=index, field=k), self.assertRaises(ValueError):
                runner.report(self.routes, events)

    def test_replay_is_bound_to_the_named_test(self):
        for k in [0, 2, 10]:
            events = self.events.copy()
            events[k] = dict(events[k], Package="other")
            with self.subTest(index=k), self.assertRaises(ValueError):
                runner.report(self.routes, events)

    def test_read_cases_do_not_dispatch(self):
        none = (0, 0, 0, 0, 0)
        for method, path in [("GET", "/v1/videos/:request_id"), ("GET", "/hailuo/v1/files/retrieve"),
                             ("POST", "/jimeng/api/common/v3/get_result_v2")]:
            for case in runner.CASES:
                self.assertEqual(runner.expected_row(method, path, case)[2], none)
        self.assertEqual(runner.expected_row("GET", "/v1/videos/:request_id", "unsupported"),
                         (404, "remote_id_unsupported", none))

    def test_images_have_no_poll_or_file_fetch(self):
        for path in ("/api/v3/images/generations", "/doubao/api/v3/images/generations"):
            with self.subTest(path=path):
                self.assertEqual(runner.expected_row("POST", path, "success"),
                                 (200, "image_url", (1, 0, 0, 1, 0)))
                self.assertEqual(runner.expected_row("POST", path, "upstream_failure"),
                                 (502, "empty_delivery", (1, 0, 0, 0, 1)))

    def test_incomplete_or_reordered_test_lifetime(self):
        events = self.events.copy()
        events[1], events[2] = events[2], events[1]
        with self.assertRaises(ValueError):
            runner.report(self.routes, events)

    def test_local_database_required(self):
        from unittest.mock import patch
        for dsn in ("postgresql://example.invalid/db", "postgresql://localhost/db?search_path=public",
                    "postgresql://localhost/db?host=/tmp&host=example.invalid",
                    "postgresql://localhost/db?host=/tmp,example.invalid", "postgres:///db?host=/tmp&service=test"):
            with self.subTest(dsn=dsn), patch.dict("os.environ", {"LAIAI_PG_TEST_DSN": dsn}), self.assertRaises(ValueError):
                runner.local_env()
