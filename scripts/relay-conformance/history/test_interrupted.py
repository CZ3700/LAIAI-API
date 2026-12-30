import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

import history as h
import interrupted as audit


class InterruptedArchive(unittest.TestCase):
    def setUp(self):
        self.key = h.SERVER + ":TestDemo"
        self.other = h.MODULE + "core/internal/relay"
        self.otherkey = self.other + ":TestOK"
        self.keys = {self.key, self.otherkey}
        self.rest = [dict(Package=self.other, Action=a, Test=t) for a, t in
                     [("start", ""), ("run", "TestOK"), ("pass", "TestOK"), ("pass", "")]]
        self.case = [dict(Package=h.SERVER, Action=a, Test=t) for a, t in
                     [("start", ""), ("run", "TestDemo"), ("fail", "TestDemo")]]
        self.child = [dict(Package=h.SERVER, Action=a, Test="TestDemo/part") for a in ("run", "fail")]

    def info(self, sample, code=1):
        return dict(code=code, segments=[dict(code=0, count=len(self.rest)), dict(code=code, count=len(sample))])

    def check_one(self, events, code=1):
        return audit.diagnose(self.rest + events, self.keys, self.info(events, code))[self.key]

    def test_missing_package_result_stays_incomplete(self):
        for events in (self.case, self.case[:2] + self.child + self.case[2:]):
            with self.subTest(size=len(events)):
                self.assertEqual(self.check_one(events)["status"], "interrupted")
                with self.assertRaisesRegex(RuntimeError, "interrupted suite"):
                    h.grade_isolated(self.rest + events, self.keys, 1, self.info(events)["segments"])
        full = self.case + [dict(Package=h.SERVER, Action="fail", Test="")]
        self.assertEqual(self.check_one(full)["status"], "fail")
        self.assertEqual(self.check_one(self.case[:2] + self.child + self.case[2:])["failures"], ["part"])

    def test_no_success_for_ambiguous_or_extra_events(self):
        for sample in (self.case[:2], self.case + self.case, self.case[:2] + self.child,
                       [*self.case[:2], dict(self.case[-1], Action="pass")],
                       [*self.case[:2], dict(self.case[-1], Test="TestOther")],
                       [*self.case[:2], dict(self.case[-1], Output="not an allowed field")],
                       self.case[:2] + self.child[::-1] + self.case[2:],
                       self.case[:2] + [dict(e, Test="TestOther/part") for e in self.child] + self.case[2:]):
            with self.subTest(size=len(sample)), self.assertRaises(RuntimeError):
                self.check_one(sample)
        for code in (0, -1, 2, True):
            with self.subTest(code=code), self.assertRaises(RuntimeError):
                self.check_one(self.case, code)

    def test_exact_boundaries_and_exits(self):
        events = self.rest + self.case
        for sample in (events[:-1], events * 2, self.case + self.rest):
            with self.assertRaises(RuntimeError):
                audit.diagnose(sample, self.keys, self.info(self.case))
        for field, value in (("code", 0), ("count", 4), ("count", 2)):
            info = self.info(self.case)
            info["segments"][1][field] = value
            with self.assertRaises(RuntimeError):
                audit.diagnose(events, self.keys, info)

    def test_diagnostic_cannot_convert_failure_to_an_ordinary_verdict(self):
        with TemporaryDirectory() as tmp:
            folder = Path(tmp)
            tests = {self.key: "server_test.go", self.otherkey: "relay_test.go"}
            manifest = {"isolate_server": True}
            regular = self.case[:2] + [dict(self.case[2], Action="pass"), dict(self.case[2], Action="pass", Test="")]
            for arm, events, code in (("base", regular, 0), ("candidate", self.case, 1)):
                f = folder / (arm + ".jsonl")
                f.write_text("".join(json.dumps(e) + "\n" for e in self.rest + events))
                manifest[arm] = dict(self.info(events, code), events=h.digest(f))
            result = audit.explain(folder, manifest, tests)
            self.assertFalse(result["complete"])
            self.assertFalse(result["unchanged"])
            self.assertEqual(result["counts"], {"pass/pass": 1, "pass/interrupted": 1})
            self.assertEqual(result["interrupted"], dict(base=[], candidate=[self.key]))
            self.assertNotEqual(audit.INCOMPLETE, 0)
            (folder / "candidate.jsonl").write_text("")
            with self.assertRaisesRegex(RuntimeError, "archive changed"):
                audit.explain(folder, manifest, tests)
