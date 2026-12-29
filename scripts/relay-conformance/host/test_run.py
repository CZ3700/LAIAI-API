from collections import defaultdict
import hashlib
import json
import unittest
from run import PACKAGE, FIELDS, OPERATIONS, expected_row, fixture_plan, fixture_input, report


def corpus():
    parents, owners = fixture_plan()
    children, records = defaultdict(list), defaultdict(list)
    for test, parent in parents.items():
        children[parent].append(test)
    for key, test in owners.items():
        records[test].append(key)

    def emit(test):
        yield dict(Action="run", Test=test)
        for key in records[test]:
            _, _, path, op, case = key
            payload = dict(zip(FIELDS, (*key, *expected_row(path, op, case))))
            yield dict(Action="output", Test=test, Output="    fixture.go:1: HOST_CASE " + json.dumps(payload))
        for child in children[test]:
            yield from emit(child)
        yield dict(Action="pass", Test=test)

    for test in children[""]:
        yield from emit(test)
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

    def test_exact_fixture_contract(self):
        parents, owners = fixture_plan()
        self.assertEqual((len(parents), len(owners)), (293, 280))
        # Independent fingerprint of names and HOST_CASE bindings captured on
        # d09fcd4. Ordering, timestamps and durations are intentionally absent.
        inventory = [sorted(parents), sorted((name, *key) for key, name in owners.items())]
        digest = hashlib.sha256(json.dumps(inventory, separators=(",", ":")).encode()).hexdigest()
        self.assertEqual(digest, "d0344deca5bb064d837af51c4d5e3d18f3f14785cbf1ff790044c7c66ee90461")

    def test_refuse_renamed_node_and_missing_parent(self):
        rows = observations()
        target = "TestE05HostJSON/caddy//v1/completions/success"
        renamed = [dict(r, Test="TestE05HostJSON/caddy/not-registered") if r.get("Test") == target else r
                   for r in rows]
        self.assertEqual(sum(r.get("Test") == target for r in rows), 3)
        without_parent = [r for r in rows if r.get("Test") != "TestE05HostCatalog/success"]
        for events in (renamed, without_parent):
            with self.assertRaises(ValueError):
                report(events)

    def test_refuse_swapped_payloads_of_same_transport_and_top_level(self):
        rows = observations()
        prefix = "TestE05HostJSON/caddy//v1/"
        first, second = [next(e for e in rows if e.get("Test") == prefix + path + "/success" and "Output" in e)
                         for path in ("completions", "edits")]
        first["Output"], second["Output"] = second["Output"], first["Output"]
        with self.assertRaises(ValueError):
            report(rows)

    def test_inputs_are_fixture_specific(self):
        for method, path, kind in [("POST", "/v1/images/edits", "multipart"), ("POST", "/v1/videos", "json"),
                                   ("POST", "/v1/edits", "json"), ("GET", "/v1/responses", "upgrade"),
                                   ("GET", "/v1/responses/:response_id", "none")]:
            self.assertEqual(fixture_input(method, path), kind)
        with self.assertRaises(ValueError):
            fixture_input("GET", "/not-registered")

    def test_refuse_moved_observation(self):
        rows = observations()
        index = next(i for i, r in enumerate(rows) if "Output" in r)
        rows.append(rows.pop(index))
        with self.assertRaises(ValueError):
            report(rows)
