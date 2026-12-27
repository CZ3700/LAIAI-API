"""Evidence must keep the whole route × transport × outcome product."""
import importlib.util
import json
from pathlib import Path
import unittest


spec = importlib.util.spec_from_file_location("creative_run", Path(__file__).with_name("run.py"))
runner = importlib.util.module_from_spec(spec)
spec.loader.exec_module(runner)


class EvidenceTest(unittest.TestCase):
    def setUp(self):
        self.routes = {("POST", "/suno/submit/MUSIC"): ("POST", "/suno/submit/:action")}
        self.events = []
        for transport in ("gateway", "caddy"):
            name = runner.TEST + "/" + transport
            self.events.append({"Action": "run", "Test": name})
            for case, http, result, sends, polls, charged, released in (
                    ("success", 200, "success", 1, 1, 1, 0),
                    ("unauthorized", 401, "missing_key", 0, 0, 0, 0),
                    ("unsupported", 400, "model_unavailable", 0, 0, 0, 0),
                    ("upstream_failure", 400, "invalid_request", 1, 0, 0, 1),
                    ("setup", 200, "poll_failed", 1, 1, 0, 1)):
                row = dict(method="POST", path="/suno/submit/MUSIC", case=case, http=http, result=result,
                           submits=sends, polls=polls, reads=0, captured=charged, released=released)
                self.events.append({"Action": "output", "Test": name,
                                    "Output": "  matrix_test.go:1: CREATIVE " + json.dumps(row)})
            self.events.append({"Action": "pass", "Test": name})
        self.events.insert(0, {"Action": "run", "Test": runner.TEST})
        self.events.extend([{"Action": "pass", "Test": runner.TEST}, {"Action": "pass"}])

    def test_complete_and_partial(self):
        rows, setup = runner.report(self.routes, self.events)
        self.assertEqual(len(rows), 8)
        self.assertEqual(len(setup), 2)
        for missing in range(len(self.events)):
            with self.subTest(missing=missing), self.assertRaises(ValueError):
                runner.report(self.routes, self.events[:missing] + self.events[missing + 1:])

    def test_duplicate_and_failed(self):
        for extra in (self.events[2], self.events[0], {"Action": "skip"}, {"Action": "fail"}):
            with self.subTest(extra=extra), self.assertRaises(ValueError):
                runner.report(self.routes, self.events + [extra])

    def test_zero_dispatch_is_required(self):
        for field in ("submits", "polls", "reads", "captured", "released"):
            event = self.events[3]
            bad = event["Output"].replace(f'"{field}": 0', f'"{field}": 1')
            with self.subTest(field=field), self.assertRaises(ValueError):
                runner.report(self.routes, self.events[:3] + [dict(event, Output=bad)] + self.events[4:])

    def test_reject_unverified_status_or_protocol_result(self):
        for field, value in (("http", 500), ("result", "ok"), ("captured", True)):
            event = self.events[2]
            prefix, payload = event["Output"].split(" CREATIVE ")
            bad = json.loads(payload)
            bad[field] = value
            forged = dict(event, Output=prefix + " CREATIVE " + json.dumps(bad))
            with self.subTest(field=field), self.assertRaises(ValueError):
                runner.report(self.routes, self.events[:2] + [forged] + self.events[3:])

    def test_missing_named_prefix_or_action(self):
        for path, count in [("/:mode/mj/submit/change", 3), ("/suno/submit/:action", 2),
                            ("/mj/submit/video", 1)]:
            with self.subTest(path=path):
                self.assertEqual(len(runner.expand(path)), count)
