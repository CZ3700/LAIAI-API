import copy
import unittest

import restart


class AuditTest(unittest.TestCase):
    def setUp(self):
        self.plan = restart.plan(10, 1234)
        self.rows = []
        for i, point in enumerate(self.plan, 1):
            case = restart.case_id(i)
            self.rows.append(dict(
                case=case, point=point, kill="SIGKILL", recovery_ms=20,
                event_hash=f"{i:064x}", **restart.expected(case, point),
            ))

    def test_full_and_smoke_are_balanced_and_reproducible(self):
        full = restart.plan(1000, 1234)
        self.assertEqual(full[:10], self.plan)
        self.assertNotEqual(full, restart.plan(1000, 1235))
        for p in restart.POINTS:
            self.assertEqual(full.count(p), 100)
        result = restart.audit(self.plan, self.rows)
        self.assertEqual(result["scope"], "smoke")
        self.assertEqual(result["unknown"], 1)
        self.assertEqual(result["delivered"], 8)

    def test_missing_duplicated_reordered(self):
        for broken in [self.rows[:-1], self.rows + self.rows[-1:], self.rows[::-1]]:
            with self.assertRaises(ValueError):
                restart.audit(self.plan, broken)

    def test_unbalanced_plan_and_unexpected_report_fields(self):
        points = list(self.plan)
        points[0] = points[1]
        rows = copy.deepcopy(self.rows)
        rows[0].update(point=points[0], **restart.expected(rows[0]["case"], points[0]))
        with self.assertRaises(ValueError):
            restart.audit(points, rows)
        self.rows[0]["extra_data"] = "fixture"
        with self.assertRaises(ValueError):
            restart.audit(self.plan, self.rows)

    def test_corrupted_receipt_fails_closed(self):
        target = self.plan.index("running")
        for field, value in (
            ("kill", "SIGTERM"), ("posts", 2), ("artifact", "f"*64),
            ("status", "running"), ("hooks", 2), ("attempts", 0),
            ("effect", "unknown"), ("captures", 2), ("events", 2),
            ("event_hash", self.rows[(target + 1) % 10]["event_hash"]),
            ("downloads", 0), ("polls", 1), ("recovery_ms", -1),
            ("posts", True), ("event_hash", 1),
        ):
            with self.subTest(field):
                broken = copy.deepcopy(self.rows)
                broken[target][field] = value
                with self.assertRaises(ValueError):
                    restart.audit(self.plan, broken)

    def test_unknown_cannot_turn_into_success(self):
        affected = self.rows[self.plan.index("unknown")]
        affected["reason"] = ""
        with self.assertRaises(ValueError):
            restart.audit(self.plan, self.rows)

    def test_archived_summary_and_seed_match(self):
        report = dict(
            manifest=dict(seed=1234, plan_sha256=restart.plan_digest(self.plan)),
            summary=restart.audit(self.plan, self.rows), cases=self.rows,
        )
        self.assertEqual(restart.verify(report), report["summary"])
        report["summary"]["unknown"] = 0
        with self.assertRaises(ValueError):
            restart.verify(report)
        report["manifest"]["seed"] = 5678
        with self.assertRaises(ValueError):
            restart.verify(report)

    def test_go_report_requires_complete_execution(self):
        events = [{"Action": "run", "Test": restart.TEST},
                  {"Action": "pass", "Test": restart.TEST},
                  {"Action": "pass"}]
        self.assertTrue(restart.complete(events))
        for broken in [events[:-1], events[1:], events + events,
                       events + [{"Action": "skip", "Test": restart.TEST + "/late"}],
                       events + [{"Action": "fail"}]]:
            self.assertFalse(restart.complete(broken))


if __name__ == "__main__":
    unittest.main()
