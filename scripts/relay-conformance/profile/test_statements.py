import json
import unittest

from statements import METADATA, N, parse, summarize


class StatementCapture(unittest.TestCase):
    @staticmethod
    def event(n, phase, **replace):
        row = dict(phase=phase, n=n, site="ledger.(*Store).Update", kind="WITH", us=32, failed=False)
        row.update(replace)
        return row

    def setUp(self):
        self.rows = [self.event(i, phase) for i in range(1, N + 1) for phase in ("before", "after")]

    def test_receipt_and_phase_coverage_required(self):
        log = "\n".join("R14_SQL " + json.dumps(r) for r in self.rows)
        with self.assertRaises(RuntimeError):
            parse(log)
        log += "\n" + METADATA + "\n--- PASS: TestR14StatementProfile (0.8s)"
        self.assertEqual(parse(log), self.rows)
        with self.assertRaises(RuntimeError):
            summarize(self.rows[:-1])

    def test_warm_and_workers_not_added_to_sync_counts(self):
        self.rows.extend([self.event(1, "after"), self.event(0, "detached"), self.event(N, "before")])
        summary = summarize(self.rows)
        self.assertEqual(summary["synchronous"]["json"]["after"], [1, 1, 1])
        self.assertEqual(summary["synchronous"]["sse"]["before"], [1, 1, 2])
        self.assertEqual(summary["detached"], 1)

    def test_reject_wrong_category_and_unexpected_fields(self):
        for replacement in (
            dict(data="unexpected"), dict(site="contains spaces"), dict(kind="not SQL"),
            dict(us=False), dict(us=-1), dict(failed=1), dict(n=0), dict(phase="detached"),
        ):
            bad = dict(self.rows[0], **replacement)
            with self.assertRaises(RuntimeError):
                summarize([bad, *self.rows[1:]])
