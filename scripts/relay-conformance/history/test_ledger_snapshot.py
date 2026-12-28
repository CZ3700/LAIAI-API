import json
import os
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

import ledger_snapshot as snap


class LedgerProjectionTest(unittest.TestCase):
    def setUp(self):
        root = TemporaryDirectory()
        self.addCleanup(root.cleanup)
        self.before = Path(root.name) / "before.json"
        self.after = Path(root.name) / "after.json"
        self.clean = dict.fromkeys(snap.FIELDS, 0)
        self.clean.update(version=1, account_rows=2, journal_rows=3, task_rows=4, hold_rows=4)
        self.before.write_text(json.dumps(self.clean))

    def compare(self, **delta):
        self.after.write_text(json.dumps({**self.clean, **delta}))
        return snap.compare(self.before, self.after)

    def test_clean_and_live(self):
        self.assertEqual("consistent", self.compare()["status"])
        self.before.write_text(json.dumps({**self.clean, "active_holds": 1, "pending_tasks": 1}))
        report = self.compare(active_holds=1, pending_tasks=1)
        self.assertEqual("in_flight", report["status"])
        self.assertEqual([], report["changed"])

    def test_empty_databases_are_not_evidence(self):
        empty = dict.fromkeys(snap.FIELDS, 0)
        empty["version"] = 1
        self.before.write_text(json.dumps(empty))
        self.assertEqual("review", self.compare(**empty)["status"])

    def test_preserved_anomalies_still_block(self):
        for name in snap.ANOMALIES:
            with self.subTest(name=name):
                self.before.write_text(json.dumps({**self.clean, name: 1,
                                                   "active_holds": 1}))
                report = self.compare(**{name: 1, "active_holds": 1})
                self.assertEqual("review", report["status"])
                self.assertEqual([], report["changed"])
                self.assertEqual([name], report["before_issues"])
                self.assertEqual([name], report["after_issues"])

    def test_even_a_cleared_problem_or_changed_total_requires_review(self):
        self.assertEqual(["task_rows"], self.compare(task_rows=2)["changed"])
        self.assertEqual("review", self.compare(account_rows=3)["status"])
        self.before.write_text(json.dumps({**self.clean, "posted_drift": 1}))
        report = self.compare()
        self.assertEqual("review", report["status"])
        self.assertEqual(["posted_drift"], report["before_issues"])

    def test_reject_bad_format_and_impossible_counts(self):
        for delta in [dict(version=True), dict(hold_rows=-1), dict(account_rows=2.0),
                      dict(extra="private"), dict(version=2), dict(task_state=3, task_binding=2),
                      dict(orphan_captures=4), dict(unbound_active_tasks=1), dict(pending_tasks=5),
                      dict(missing_accounts=8), dict(capture_mismatch=5), dict(held_drift=3)]:
            with self.subTest(delta=delta), self.assertRaises(ValueError):
                self.compare(**delta)
        for bad in ["", "null", "[]", "{}", " " * 4097, self.before.read_text().replace(
                '"version": 1', '"version": 1,"version": 1')]:
            self.after.write_text(bad)
            with self.assertRaises(ValueError):
                snap.compare(self.before, self.after)
        self.after.unlink()
        os.link(self.before, self.after)
        with self.assertRaises(ValueError):
            snap.compare(self.before, self.after)

    def test_no_raw_inputs_in_errors(self):
        self.after.write_text('{"secret":"private-needle"}')
        outcome, code = snap.result(self.before, self.after)
        self.assertEqual(2, code)
        self.assertEqual({"status": "invalid"}, outcome)
        self.assertEqual(2, snap.result(self.before, self.after.with_name("no-snapshot"))[1])
        self.compare(held_drift=1)
        self.assertEqual(1, snap.result(self.before, self.after)[1])
        self.compare()
        self.assertEqual(0, snap.result(self.before, self.after)[1])
