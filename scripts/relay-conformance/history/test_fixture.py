from copy import deepcopy
from hashlib import sha256
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import fixture as study
import history as h


class FixtureComparison(unittest.TestCase):
    def setUp(self):
        self.legacy = (b"header\nCREATE TABLE users (\n    id INTEGER PRIMARY KEY AUTOINCREMENT,\n"
                       b"    name TEXT\n);\nCREATE TABLE org_members (\nrest")
        self.uid = self.legacy.replace(b"    name", b"    uid TEXT UNIQUE,\n    name")
        self.users = self.uid.replace(b"    name", b"    mobile TEXT,\n    name")
        self.modern = self.users.replace(b"CREATE TABLE org_members (", (
            b"CREATE TABLE user_kyc (\n);\nCREATE TABLE redemption_codes (\n);\n"
            b"CREATE TABLE redemption_logs (\n);\nCREATE TABLE org_members ("))

    def variants(self, old, new):
        with patch.object(study, "PINS", (sha256(old).hexdigest(), sha256(new).hexdigest())):
            return study.variants(old, new)

    def test_only_the_registered_schema_changes(self):
        self.assertEqual(self.variants(self.legacy, self.modern), {
            "original": self.legacy, "uid": self.uid, "users": self.users, "tables": self.modern})

    def test_drift_and_changed_assertions_cannot_enter(self):
        with self.assertRaises(RuntimeError):
            study.variants(self.legacy, self.modern)
        for new in (self.modern + b"more", b"x" + self.modern, self.users,
                    self.modern.replace(b"uid TEXT", b"uad TEXT"),
                    self.modern.replace(b"CREATE TABLE user_kyc", b"CREATE TABLE org_members")):
            with self.subTest(size=len(new)), self.assertRaises(RuntimeError):
                self.variants(self.legacy, new)

    def observation(self, status, children=()):
        return dict(status=status, children=set(children), skipped=[], failures=[])

    def comparison(self):
        key = h.SERVER + ":TestOriginal"
        rest = h.MODULE + "core/internal/relay:TestRetired"
        tests = {key: study.FILE, rest: sorted(h.RETIRED)[0]}
        results = {arm: {key: self.observation("pass")} for arm in study.ARMS}
        results["base"][rest] = self.observation("pass")
        results["original"][key] = self.observation("interrupted")
        return tests, results, key

    def test_later_success_does_not_hide_interruption_or_retired_tests(self):
        tests, results, key = self.comparison()
        report = study.summarize(tests, results)
        self.assertEqual(report["transitions"], {"interrupted/pass/pass/pass": 1})
        self.assertEqual(report["matching_pass"], {"uid": 1, "users": 1, "tables": 1})
        self.assertEqual(report["comparisons"]["original"]["counts"],
                         {"pass/interrupted": 1, "pass/not-built": 1})
        self.assertFalse(report["complete"])
        self.assertEqual(study.outcome(report), 3)
        self.assertEqual(report["observations"][key], ["pass", "interrupted", "pass", "pass", "pass"])
        results["original"][key] = self.observation("pass")
        complete = study.summarize(tests, results)
        self.assertTrue(complete["complete"])
        self.assertEqual(study.outcome(complete), 1)

    def test_identical_children_required_and_relapse_retained(self):
        tests, results, key = self.comparison()
        results["uid"][key] = self.observation("pass", ["new"])
        results["users"][key] = self.observation("skip")
        results["tables"][key] = self.observation("fail")
        report = study.summarize(tests, results)
        self.assertEqual(report["matching_pass"], {"uid": 0, "users": 0, "tables": 0})
        self.assertEqual(report["transitions"], {"interrupted/pass/skip/fail": 1})
        rows = report["comparisons"]["uid"]["rows"]
        self.assertEqual(next(r["added_children"] for r in rows if r["path"] == study.FILE), ["new"])

    def test_missing_run_or_wrong_case_set_rejected(self):
        for arm in study.ARMS:
            tests, results, key = self.comparison()
            del results[arm][key]
            with self.assertRaises(RuntimeError):
                study.summarize(tests, results)
            del results[arm]
            with self.assertRaises(RuntimeError):
                study.summarize(tests, results)

    def test_process_events_are_bound_to_arms(self):
        key = h.SERVER + ":TestOriginal"
        other = h.MODULE + "core/internal/task"
        keys = {other + ":TestOther", key}
        actions = [("start", ""), ("run", "TestOther"), ("pass", "TestOther"), ("pass", "")]
        events = [dict(Package=other, Action=a, Test=t) for a, t in actions]
        events += [dict(Package=h.SERVER, Action=a, Test=t)
                   for a, t in [("start", ""), ("run", "TestOriginal"), ("fail", "TestOriginal")]]
        with TemporaryDirectory() as folder:
            path = Path(folder) / "original.jsonl"
            path.write_text("".join(json.dumps(event) + "\n" for event in events))
            run = dict(events=h.digest(path), code=1, segments=[dict(code=0, count=4), dict(code=1, count=3)])
            self.assertEqual(study.read_run(path, run, keys)[key]["status"], "interrupted")
            wrong = deepcopy(run)
            wrong["segments"][-1]["code"] = 0
            with self.assertRaises(RuntimeError):
                study.read_run(path, wrong, keys)
            path.write_text(path.read_text() + "{}\n")
            with self.assertRaises(RuntimeError):
                study.read_run(path, run, keys)
