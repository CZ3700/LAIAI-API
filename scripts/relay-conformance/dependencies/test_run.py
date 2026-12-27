import copy
import json
import subprocess
import unittest
from unittest.mock import patch

import run


class DependencyTest(unittest.TestCase):
    def setUp(self):
        self.rows = [run.expected(name) for name in run.CASES]
        self.rows[1].update(receipt_sockets=2, receipt_refused=5, receipt_ms=8)
        for i, row in enumerate(self.rows):
            row.update(cut_ms=7, recovery_ms=20, sockets=3, refused=4,
                       event_hashes=[f"{i * 2 + n:064x}" for n in (1, 2)])

    def test_evidence(self):
        self.assertEqual(run.audit(self.rows)["captures"], 4)
        for damaged in ([], self.rows[:1], self.rows[::-1], self.rows * 2):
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
                           ("epoch_delta", 2), ("stale_writes", 1),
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
                           ("receipt_ms", -1), ("receipt_phase", "terminal"),
                           ("receipt_reason", ""), ("receipt_stored", "bound"),
                           ("receipt_ready", [200, 200]), ("receipt_recovered", [503, 200]),
                           ("live_poll", 0)):
            with self.subTest(key=key):
                damaged = copy.deepcopy(self.rows)
                damaged[1][key] = wrong
                with self.assertRaises(ValueError):
                    run.audit(damaged)

    def test_archived_report(self):
        report = dict(cases=self.rows, summary=run.audit(self.rows),
                      manifest=dict(race=True, gateways=2, create_rpm=2))
        self.assertEqual(run.verify(report), report["summary"])
        for key, wrong in (("race", False), ("gateways", 1), ("create_rpm", 3)):
            damaged = copy.deepcopy(report)
            damaged["manifest"][key] = wrong
            with self.assertRaises(ValueError):
                run.verify(damaged)
        report["summary"]["captures"] -= 1
        with self.assertRaises(ValueError):
            run.verify(report)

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
