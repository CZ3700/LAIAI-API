import copy
import json
import subprocess
import unittest
from unittest.mock import patch

import run

COMMIT = "ab" * 20
MANIFEST = dict(
    race=True, gateways=2, create_rpm=2, dirty=False, commit=COMMIT,
    started="2026-12-27T07:00:00.000000+00:00",
    finished="2026-12-27T07:02:00.000000+00:00",
    go="go version go1.26.10 darwin/arm64", pg="postgres (PostgreSQL) 16.14",
    redis="Redis server v=7.4.12 sha=00000000:1 malloc=libc bits=64 build=c07285619f71ed14",
)


class DependencyTest(unittest.TestCase):
    def setUp(self):
        self.rows = [run.expected(name) for name in run.CASES]
        self.rows[1].update(receipt_sockets=2, receipt_refused=5, receipt_ms=8)
        for i, row in enumerate(self.rows):
            row.update(cut_ms=7, recovery_ms=20, sockets=3, refused=4,
                       event_hashes=[f"{i * 2 + n:064x}" for n in range(1, len(row["posts"]) + 1)])
            if row["name"].endswith("-renewal"):
                pg = row["name"].startswith("postgres")
                times = [4000, 6500, 9000, 11500, 16500] + ([30300] if pg else [])
                slots = ["original", "renewed", "renewed", "gone", "gone", "gone"] if pg else ["original"] * 4 + ["gone"]
                leases = ["held"] * 5 + ["expired"] if pg else ["held"] + ["released"] * 4
                row.update(cut_ms=16600, recovery_ms=14000 if pg else 200, cancel_ms=10000 if pg else 5000,
                           redis_ttl_ms=14999, pg_ttl_ms=29990,
                           observations=[dict(ms=ms, redis=r, pg=p) for ms, r, p in zip(times, slots, leases)])

    def test_evidence(self):
        self.assertEqual(run.audit(self.rows)["captures"], 6)
        for damaged in ([], self.rows[:1], self.rows[::-1], self.rows * 2):
            with self.assertRaises(ValueError):
                run.audit(damaged)

    def test_keyed_reservations_require_ownership_and_final_disposition(self):
        for i, epochs, resolution in ((0, [2], "reused"), (2, [2, 4], "expired")):
            sample = self.rows[i]
            self.assertEqual(sample.get("reservation_epochs"), epochs)
            self.assertEqual(sample.get("reservation_resolution"), resolution)
            for key, value in (("reservation_epochs", [1]), ("reservation_epochs", [2, 2]),
                               ("reservation_resolution", "unresolved"), ("reservation_view", 200),
                               ("reservation_live", 1), ("reservation_admitted", 1)):
                with self.subTest(case=sample["name"], key=key):
                    damaged = copy.deepcopy(self.rows)
                    damaged[i][key] = value
                    with self.assertRaises(ValueError):
                        run.audit(damaged)
            for key in ("reservation_resolution", "reservation_epochs", "reservation_view",
                        "reservation_live", "reservation_admitted"):
                damaged = copy.deepcopy(self.rows)
                del damaged[i][key]
                with self.assertRaises(ValueError):
                    run.audit(damaged)

    def test_faults_are_independent_and_non_repeating(self):
        for key, wrong in (("reason", "database"), ("sockets", 0), ("refused", 0),
                           ("blocked", [503, 202]), ("ready", [200, 200]),
                           ("live", [200, 503]), ("recovered", [503, 200]),
                           ("redis_usage", [1, 2, 3]), ("pg_usage", [1, 2, 2]),
                           ("posts", [2, 1]), ("polls", [2, 1]),
                           ("captures", [True, 1]), ("events", [2, 1]),
                           ("attempts", [1, 0]), ("leases", 1), ("backlog", 1),
                           ("epoch_delta", 2), ("stale_writes", 1), ("revision_delta", 1),
                           ("vendor_pending", 1), ("wrong_signatures_rejected", 1),
                           ("effect", ["unknown", "accepted"]),
                           ("status", ["failed", "succeeded"]),
                           ("artifact", ["x", "y"]), ("unknown_field", True),
                           ("event_hashes", self.rows[1]["event_hashes"])):
            with self.subTest(key=key):
                damaged = copy.deepcopy(self.rows)
                damaged[0][key] = wrong
                with self.assertRaises(ValueError):
                    run.audit(damaged)

    def test_ambiguous_postgres_receipt(self):
        for key, wrong in (("receipt_sockets", 0), ("receipt_refused", 0),
                           ("receipt_ms", -1), ("receipt_ms", self.rows[1]["recovery_ms"] + 1),
                           ("receipt_phase", "terminal"),
                           ("receipt_reason", ""), ("receipt_stored", "bound"),
                           ("receipt_retry", ["queued", "dispatching", None]),
                           ("receipt_get", ["succeeded", "terminal", None]),
                           ("receipt_ready", [200, 200]), ("receipt_recovered", [503, 200]),
                           ("live_poll", 0)):
            with self.subTest(key=key):
                damaged = copy.deepcopy(self.rows)
                damaged[1][key] = wrong
                with self.assertRaises(ValueError):
                    run.audit(damaged)

    def test_archived_report(self):
        report = dict(cases=self.rows, summary=run.audit(self.rows), manifest=MANIFEST.copy())
        self.assertEqual(run.verify(report, COMMIT), report["summary"])
        report["summary"]["captures"] -= 1
        with self.assertRaises(ValueError):
            run.verify(report, COMMIT)

    def test_archive_revision_must_be_independent(self):
        report = dict(cases=self.rows, summary=run.audit(self.rows), manifest=MANIFEST.copy())
        with patch.object(run, "read", return_value="1" * 40):
            with self.assertRaises(ValueError):
                run.verify(report)
            self.assertEqual(run.verify(report, COMMIT), report["summary"])
        with patch.object(run, "read", return_value=COMMIT):
            with self.assertRaises(ValueError):
                run.verify(report, "")

    def test_duplicate_archive_keys(self):
        with self.assertRaises(ValueError):
            run.decode_report('{"manifest":{"dirty":true,"dirty":false}}')

    def test_every_manifest_field_required(self):
        for key in MANIFEST:
            with self.subTest(key=key):
                manifest = MANIFEST.copy()
                del manifest[key]
                with self.assertRaises(ValueError):
                    run.check_manifest(manifest, COMMIT)

    def test_invalid_metadata(self):
        for key, wrong in (("race", 1), ("dirty", True), ("dirty", 0), ("gateways", 2.0),
                           ("create_rpm", 3), ("extra", None), ("commit", "0" * 40),
                           ("commit", "c" * 40), ("commit", "ab123"), ("commit", "G" * 40),
                           ("go", "go version go1.20 linux/amd64"), ("pg", "postgres (PostgreSQL) 15.1"),
                           ("redis", "Redis server v=7.4.12"), ("started", "2026-12-27"),
                           ("started", "2026-13-27T07:00:00.000000+00:00"),
                           ("finished", MANIFEST["started"]), ("finished", "2026-12-26T07:00:00.000000+00:00"),
                           ("finished", "2026-12-27T09:02:00.000000+02:00"),
                           ("started", "2026-12-27T07:00:00.000000")):
            with self.subTest(key=key, wrong=wrong):
                with self.assertRaises(ValueError):
                    run.check_manifest(dict(MANIFEST, **{key: wrong}), COMMIT)

    def test_natural_renewals(self):
        for i in (2, 3):
            for key, wrong in (("cut_ms", 120), ("cancel_ms", 8000), ("redis_ttl_ms", 5000),
                               ("pg_ttl_ms", 5000), ("late_ready", [503, 200]),
                               ("observations", self.rows[i]["observations"][:-1])):
                with self.subTest(case=i, key=key):
                    damaged = copy.deepcopy(self.rows)
                    damaged[i][key] = wrong
                    with self.assertRaises(ValueError):
                        run.audit(damaged)
            for key, wrong in (("redis", "gone"), ("pg", "expired"), ("ms", 9000)):
                damaged = copy.deepcopy(self.rows)
                damaged[i]["observations"][1][key] = wrong
                with self.assertRaises(ValueError):
                    run.audit(damaged)

    def test_fragmented_go_output(self):
        events = [dict(Action="run", Test=run.TEST)]
        for row in self.rows:
            test = run.TEST + "/" + row["name"]
            data = "    foo.go:42: " + run.PREFIX + json.dumps(row) + "\n"
            events.append(dict(Action="run", Test=test))
            for offset in range(0, len(data), 39):
                events.append(dict(Action="output", Test=test, Output=data[offset:offset + 39]))
            events.append(dict(Action="pass", Test=test))
        events.extend([dict(Action="pass", Test=run.TEST), dict(Action="pass")])
        output = "\n".join(json.dumps(event) for event in events)
        with patch.object(run.subprocess, "run", return_value=subprocess.CompletedProcess([], 0, output)):
            self.assertEqual(run.run(), self.rows)

    def test_go_events(self):
        events = [("run", run.TEST)]
        for name in run.CASES:
            events.extend((action, f"{run.TEST}/{name}") for action in ("run", "pass"))
        events.extend([("pass", run.TEST), ("pass", "")])
        self.assertTrue(run.complete(events))
        for broken in [events[1:], events[:-1], events[:1] + events[3:],
                       events + [("skip", "test")], events + [("fail", "")]]:
            self.assertFalse(run.complete(broken))
