import unittest

from history import grade, preserve, compare, support


class HistoryTests(unittest.TestCase):
    def setUp(self):
        self.pkg = "github.com/laiai/laiai-next/core/internal/server"
        self.key = self.pkg + ":TestOld"
        self.raw = [self.ev("start"), self.ev("run", "TestOld"),
                    self.ev("pass", "TestOld"), self.ev("pass")]

    def ev(self, action, name=""):
        return dict(Package=self.pkg, Test=name, Action=action)

    def test_outcomes_are_paired_per_package(self):
        a = grade(self.raw, {self.key}, 0)
        self.assertEqual(a[self.key]["status"], "pass")
        failed = [*self.raw[:2], self.ev("fail", "TestOld"), self.ev("fail")]
        b = grade(failed, {self.key}, 1)
        self.assertEqual(compare(a, b, {self.key: "old.go"})["counts"], {"pass/fail": 1})

    def test_skip_is_never_a_success(self):
        events = self.raw[:2] + [self.ev("run", "TestOld/off"),
                                 self.ev("skip", "TestOld/off")] + self.raw[2:]
        b = grade(events, {self.key}, 0)
        self.assertEqual(b[self.key]["status"], "skip")
        self.assertEqual(b[self.key]["skipped"], ["off"])
        self.assertEqual(grade([*self.raw[:2], self.ev("skip", "TestOld"),
                                self.raw[-1]], {self.key}, 0)[self.key]["status"], "skip")

    def test_reject_partial_processes_and_contradictions(self):
        for records, code in [
            (self.raw[:-1], 0), (self.raw[1:], 0), (self.raw, 1), (self.raw, 2),
            (self.raw + self.raw, 0), (self.raw[:-2] + self.raw[-1:], 0),
            (self.raw + [self.ev("run", "TestOld")], 0),
            (self.raw[:-1] + [self.ev("fail")], 1),
            (self.raw[:2] + [self.ev("fail", "TestOld")] + self.raw[-1:], 0),
            (self.raw[:2] + [self.ev("run", "TestOld/unresolved")] + self.raw[2:], 0),
            (self.raw[:2] + [self.ev("run", "TestOld/child"),
                             self.ev("fail", "TestOld/child")] + self.raw[2:], 0),
        ]:
            with self.subTest(code=code, records=records), self.assertRaises(RuntimeError):
                grade(records, {self.key}, code)

    def test_inventory_detects_missing_or_additional_tests(self):
        with self.assertRaises(RuntimeError):
            grade(self.raw, {self.key, self.key + "2"}, 0)
        with self.assertRaises(RuntimeError):
            grade(self.raw, set(), 0)

    def test_reduced_subtest_coverage_is_explicit_even_for_passing_parents(self):
        original = self.raw[:2] + [self.ev("run", "TestOld/a"),
                                   self.ev("pass", "TestOld/a")] + self.raw[2:]
        a = grade(original, {self.key}, 0)
        b = grade(self.raw, {self.key}, 0)
        result = compare(a, b, {self.key: "old.go"})
        self.assertEqual(result["rows"][0]["missing_children"], ["a"])
        self.assertFalse(result["unchanged"])
        self.assertTrue(compare(a, a, {self.key: "old.go"})["unchanged"])

    def test_reject_reordered_and_unterminated_subtests(self):
        for middle in [
            [self.ev("run", "TestOld/a"), self.ev("pass", "TestOld"),
             self.ev("pass", "TestOld/a")],
            [self.ev("pass", "TestOld/a"), self.ev("pass", "TestOld")],
        ]:
            with self.assertRaises(RuntimeError):
                grade([*self.raw[:2], *middle, self.raw[-1]], {self.key}, 0)

    def test_exclusion_and_warmup_are_visible(self):
        a = grade(self.raw, {self.key}, 0)
        entry = compare(a, {}, {self.key: "old.go"})["rows"][0]
        self.assertEqual(entry["candidate"], "not-built")
        self.assertEqual(support("core/internal/relay/bench_perf_test.go"), "old-warmup")
        self.assertEqual(support("core/internal/relay/tpm_test.go"), "retired-api")
        self.assertEqual(support("core/internal/other/tpm_test.go"), "original")

    def test_output_never_contains_request_data(self):
        event = dict(self.ev("output", "TestOld"), Output="request and upstream here")
        self.assertIsNone(preserve(event))
        event["Action"] = "pass"
        self.assertEqual(preserve(event), self.ev("pass", "TestOld"))
