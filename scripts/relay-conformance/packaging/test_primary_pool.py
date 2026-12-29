import contextlib
import copy
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import primary_pool as pool


def sample():
    return {
        "server": {"max_connections": 160, "reserved_connections": 0, "superuser_reserved_connections": 3},
        "other": 10, "margin": 7,
        "pools": {
            "gateway": {"peak": 2, "open": 56, "idle": 24, "completion_reserve": True},
            "admin": {"peak": 1, "open": 16, "idle": 4, "completion_reserve": False},
            "worker": {"peak": 1, "open": 12, "idle": 4, "completion_reserve": False},
        },
    }


class PrimaryPool(unittest.TestCase):
    def test_exact_fit_and_reserve_within_existing_slots(self):
        plan = sample()
        original = copy.deepcopy(plan)
        counts, overlay = pool.evaluate(plan)
        self.assertEqual(plan, original)
        self.assertEqual(counts, dict(available=140, planned=140, idle=56, completion=2, remaining=0))
        self.assertEqual(set(overlay), {"services"})
        self.assertEqual(set(overlay["services"]), {"core", "core-admin", "core-worker"})
        for role, service in (("gateway", "core"), ("admin", "core-admin"), ("worker", "core-worker")):
            row = plan["pools"][role]
            self.assertEqual(overlay["services"][service], {"environment": {
                "LAIAI_DB_MAX_OPEN_CONNS": str(row["open"]),
                "LAIAI_DB_MAX_IDLE_CONNS": str(row["idle"]),
                "LAIAI_DB_COMPLETION_RESERVE": "1" if role == "gateway" else "0",
            }})

    def test_all_role_multiple_instances_idle_zero(self):
        plan = sample()
        plan["pools"] = {"all": dict(peak=3, open=4, idle=0, completion_reserve=True)}
        counts, overlay = pool.evaluate(plan)
        self.assertEqual(counts, dict(available=140, planned=12, idle=0, completion=3, remaining=128))
        self.assertEqual(set(overlay["services"]), {"core"})

    def test_exceeds_by_one_or_additional_instance(self):
        for role, key, value in (("worker", "open", 13), ("gateway", "peak", 3), ("admin", "peak", 2)):
            plan = sample()
            plan["pools"][role][key] = value
            with self.assertRaisesRegex(ValueError, "exceed"):
                pool.evaluate(plan)

    def test_both_server_reservations_and_external_consumers(self):
        for key in ("reserved_connections", "superuser_reserved_connections", "other", "margin"):
            plan = sample()
            scope = plan if key in plan else plan["server"]
            scope[key] += 1
            with self.assertRaisesRegex(ValueError, "exceed"):
                pool.evaluate(plan)

    def test_no_implicit_role_or_unknown_service(self):
        for names in ([], ["gateway"], ["gateway", "admin"], ["all", "worker"],
                      ["gateway", "admin", "worker", "all"], ["core"], ["redis"]):
            plan = sample()
            plan["pools"] = {k: dict(peak=1, open=4, idle=1, completion_reserve=False) for k in names}
            with self.assertRaises(ValueError):
                pool.evaluate(plan)

    def test_missing_fields_and_unexpected_keys(self):
        for route in ((), ("server",), ("pools", "worker")):
            plan = sample()
            node = plan
            for key in route:
                node = node[key]
            for key in list(node):
                value = node.pop(key)
                with self.assertRaises(ValueError):
                    pool.evaluate(plan)
                node[key] = value
            node["unaccounted"] = 7
            with self.assertRaises(ValueError):
                pool.evaluate(plan)

    def test_bad_counts_and_no_headroom(self):
        for key, value in (("margin", 0), ("other", -1), ("margin", 1.0),
                           ("max_connections", True), ("max_connections", 0),
                           ("reserved_connections", -1), ("superuser_reserved_connections", "0")):
            plan = sample()
            (plan if key in plan else plan["server"])[key] = value
            with self.assertRaises(ValueError):
                pool.evaluate(plan)

    def test_invalid_gateway_and_control_plane(self):
        for role, key, value in (("gateway", "peak", 0), ("worker", "open", 0),
                                 ("gateway", "open", 3), ("admin", "idle", 17),
                                 ("worker", "idle", -1), ("gateway", "completion_reserve", 1),
                                 ("admin", "completion_reserve", True), ("worker", "completion_reserve", True)):
            plan = sample()
            if value == 3:
                plan["pools"][role]["idle"] = 0
            plan["pools"][role][key] = value
            with self.assertRaises(ValueError):
                pool.evaluate(plan)

    def test_non_objects_and_duplicate_keys_even_when_values_identical(self):
        for text in ("null", "0", "[]", '{"server":{},"server":{}}',
                     '{"pools":{"all":{"peak":1,"peak":1}}}'):
            with self.assertRaises(ValueError):
                pool.evaluate(pool.parse(text))

    def test_write_is_explicit_and_exclusive(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp, "pools.json")
            out = io.StringIO()
            with contextlib.redirect_stdout(out), patch("sys.stdin", io.StringIO(json.dumps(sample()))):
                pool.main([])
            self.assertEqual(json.loads(out.getvalue())["planned"], 140)
            self.assertFalse(path.exists())
            with contextlib.redirect_stdout(io.StringIO()), patch("sys.stdin", io.StringIO(json.dumps(sample()))):
                pool.main(["--write", str(path)])
            saved = path.read_bytes()
            self.assertEqual(json.loads(saved), pool.evaluate(sample())[1])
            with patch("sys.stdin", io.StringIO(json.dumps(sample()))), self.assertRaises(FileExistsError):
                pool.main(["--write", str(path)])
            self.assertEqual(path.read_bytes(), saved)

    def test_invalid_document_never_emits_or_writes(self):
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp, "pools.json")
            out = io.StringIO()
            plan = sample()
            plan["pools"]["worker"]["open"] = 13
            with contextlib.redirect_stdout(out), patch("sys.stdin", io.StringIO(json.dumps(plan))):
                with self.assertRaises(ValueError):
                    pool.main(["--write", str(path)])
            self.assertFalse(path.exists())
            self.assertEqual(out.getvalue(), "")
