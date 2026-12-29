import copy
import unittest

import streams


class TextStreamsTest(unittest.TestCase):
    def setUp(self):
        self.cases = {item["name"]: item for item in streams.cases()}
        self.valid = self.cases["separate"]
        self.row = {"case": self.valid["name"], "sends": 1, "status": 200, "body": self.valid["body"],
                    "route": True, "payload": True}

    def test_positive_or_corrupt(self):
        self.assertEqual(streams.inspect(self.valid, self.row), "pass")
        for case in ("conflict", "missing_done", "switch", "mixed", "repeated"):
            with self.subTest(case=case):
                changed = dict(self.row, body=self.cases[case]["body"])
                self.assertNotEqual(streams.inspect(self.valid, changed), "pass")
        for field, value in [("sends", 0), ("payload", False), ("status", 503)]:
            self.assertNotEqual(streams.inspect(self.valid, dict(self.row, **{field: value})), "pass")

    def test_aborted_after_content(self):
        wanted = self.cases["switch"]
        prefix = self.valid["body"].split("data: ")[1:3]
        head = "".join("data: " + frame for frame in prefix)
        body = head + 'data: {"error":{"type":"upstream_error"}}\n\n'
        row = dict(self.row, body=body, case=wanted["name"])
        self.assertEqual(streams.inspect(wanted, row), "pass")
        self.assertNotEqual(streams.inspect(wanted, dict(row, body=head)), "pass")
        for extra in ("data: [DONE]\n\n", body, "data: broken\n\n"):
            self.assertNotEqual(streams.inspect(wanted, dict(row, body=body + extra)), "pass")
        self.assertNotEqual(streams.inspect(wanted, dict(row, body="")), "pass")

    def test_rejection_requires_request_and_structured_error(self):
        wanted = self.cases["mixed"]
        row = dict(self.row, case="mixed", status=502, body='{"error":{"type":"upstream_error"}}')
        self.assertEqual(streams.inspect(wanted, row), "pass")
        for field, value in [("body", "{}"), ("status", 200), ("sends", 0), ("sends", 2)]:
            self.assertNotEqual(streams.inspect(wanted, dict(row, **{field: value})), "pass")
        corrupt = copy.deepcopy(row)
        corrupt["sends"] = True
        with self.assertRaises(RuntimeError):
            streams.inspect(wanted, corrupt)
