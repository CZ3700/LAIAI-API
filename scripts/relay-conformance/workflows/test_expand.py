import unittest

import expand
import join


class ExpandTest(unittest.TestCase):
    def setUp(self):
        self.revision = "b" * 40
        self.plan = {"candidate": self.revision, "new_api": join.REFERENCE,
                     "cases": [{"name": "ok"}, {"name": "missing"}]}
        self.rows = [{"mode": mode, "case": name, "candidate": left, "new_api": right,
                      "candidate_sends": str(int(left == "pass")), "new_api_sends": "1"}
                     for mode in ("sequence", "isolated")
                     for name, left, right in [("ok", "pass", "pass"), ("missing", "dispatch_count", "rejected")]]

    def check(self):
        return expand.choices(self.revision, self.plan, self.rows)

    def test_modes_and_dispatches(self):
        extra, pairs = self.check()
        self.assertEqual(len(extra), 2)
        self.assertEqual({row[0] for row in extra}, {61})
        self.assertEqual(extra[0][2:], ("1/2", "1/2"))
        for result in join.pairs_table(pairs)[0].values():
            self.assertEqual(result["both_met"], 1)
            self.assertEqual(result["neither_met"], 1)
        for row in self.rows:
            row["candidate_sends"] = "0"
        with self.assertRaises(ValueError):
            self.check()

    def test_mixed_versions(self):
        self.plan["candidate"] = "a" * 40
        with self.assertRaises(ValueError):
            self.check()

    def test_missing_or_repeated_rows(self):
        last = self.rows.pop()
        with self.assertRaises(ValueError):
            self.check()
        self.rows.append(self.rows[-1])
        with self.assertRaises(ValueError):
            self.check()
        self.rows[-1] = last
        self.rows.append(last)
        with self.assertRaises(ValueError):
            self.check()

    def test_existing_coverage_cannot_be_counted_again(self):
        self.assertEqual(expand.union({"observed": [1, 2], "outside": [0, 61], "labels_including_reserved": 4}),
                         ([1, 2, 61], [0]))
        for observed in ([1, 61], [1, 1], [0, 1]):
            with self.assertRaises(ValueError):
                expand.union({"observed": observed, "outside": [0, 61], "labels_including_reserved": 4})
