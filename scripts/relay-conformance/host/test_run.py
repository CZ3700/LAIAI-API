import json
import unittest
from run import PACKAGE, FIELDS, TESTS, OPERATIONS, CASES, PLANES, expected_row, report


def corpus():
    for test in TESTS:
        yield dict(Action="run", Test=test)
        for (method, path, op), owner in OPERATIONS.items():
            if test != owner:
                continue
            for prefix, plane in PLANES.items():
                name = f"{test}/{prefix}"
                yield dict(Action="run", Test=name + "/" + op + path + method)
                for case in CASES:
                    child = name + "/" + op + path + method
                    payload = dict(zip(FIELDS, (plane, method, path, op, case, *expected_row(path, op, case))))
                    yield dict(Action="output", Test=child, Output="    fixture.go:1: HOST_CASE " + json.dumps(payload))
                yield dict(Action="pass", Test=child)
        yield dict(Action="pass", Test=test)
    yield dict(Action="pass")


def observations():
    return [dict(Package=PACKAGE, **row) for row in corpus()]


class Proof(unittest.TestCase):
    def test_routes_and_actions(self):
        self.assertEqual(31, len({(m, p) for m, p, _ in OPERATIONS}))
        self.assertEqual(280, len(report(observations())))
        self.assertEqual((200, "failed_task", 0, 0, 0), expected_row("/v1/videos/:task_id", "lookup", "upstream_failure"))
        self.assertEqual((101, "error_502", 1, 0, 1), expected_row("/v1/responses", "responses.ws", "upstream_failure"))
        self.assertEqual((200, "hidden", 0, 0, 0), expected_row("/v1/models", "catalog", "unsupported"))

    def test_refuse_missing_or_spurious(self):
        rows = observations()
        idx = next(i for i, r in enumerate(rows) if r["Action"] == "output")
        for mutated in [rows[:-1], rows[1:], rows[:idx] + rows[idx + 1:],
                        rows[:idx] + [rows[idx]] + rows[idx:],
                        [*rows, dict(Action="skip", Test="TestE05HostVideo", Package=PACKAGE)]]:
            with self.assertRaises(ValueError):
                report(mutated)

    def test_bad_effects_or_ownership(self):
        for field, value in (("method", "PUT"), ("action", "missing"), ("http", True),
                             ("calls", 10), ("released", False), ("captured", -1),
                             ("transport", "caddy"), ("result", "lie"), ("unexpected", 0)):
            rows = observations()
            item = next(event for event in rows if "HOST_CASE" in event.get("Output", ""))
            data = json.loads(item["Output"].split(" HOST_CASE ")[1])
            item["Output"] = " HOST_CASE " + json.dumps({**data, field: value})
            with self.assertRaises(ValueError, msg=field):
                report(rows)

    def test_refuse_moved_observation(self):
        rows = observations()
        index = next(i for i, r in enumerate(rows) if "Output" in r)
        rows.append(rows.pop(index))
        with self.assertRaises(ValueError):
            report(rows)
