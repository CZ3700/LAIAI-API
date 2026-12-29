import unittest

import native_tasks as n


class NativeTasks(unittest.TestCase):
    def test_batches(self):
        a = {"task_id": "local-A", "status": "SUCCESS", "platform": "sunoapi"}
        b = {"task_id": "local-B", "status": "FAILURE", "platform": "sunoapi"}
        states = {"local-A": "SUCCESS", "local-B": "FAILURE"}
        good = {"code": "success", "data": [b, a]}
        self.assertTrue(n.matches(good, states, True))
        for value in ([a, a, b], [a], [b, b], [b, dict(a, status="SUBMITTED")],
                      [b, dict(a, task_id="other")], [b, dict(a, platform="other")]):
            self.assertFalse(n.matches(dict(good, data=value), states, True))
        self.assertFalse(n.matches({"code": "failed", "data": [a, b]}, states, True))
        self.assertFalse(n.matches(good, states, False))
        self.assertTrue(n.matches({"code": "success", "data": a}, {"local-A": "SUCCESS"}, False))

    def test_visibility(self):
        self.assertTrue(n.hidden(404, {"code": "not_found"}, "local-A", False))
        self.assertTrue(n.hidden(200, {"code": "success", "data": []}, "local-A", True))
        self.assertFalse(n.hidden(200, {"code": "success", "data": [{"task_id": "local-A"}]}, "local-A", True))
        self.assertFalse(n.hidden(404, {"hint": "local-A"}, "local-A", False))
        self.assertFalse(n.hidden(503, {"code": "failed"}, "local-A", False))

    def test_receipts(self):
        self.assertTrue(n.pending(202, {"code": "pending", "phase": "confirming", "data": "local-A"}, "5"))
        self.assertFalse(n.pending(200, {"code": "success", "data": "local-A"}, "5"))
        self.assertFalse(n.pending(202, {"code": "pending", "phase": "confirming"}, "5"))
        self.assertFalse(n.pending(202, {"code": "pending", "phase": "confirming", "data": "local-A"}, ""))

    def test_aggregate(self):
        row = n.blank()
        for field in n.CHECKS:
            row[field] = True
        row.update(posts=3, poll_ids=2, lost_posts=1, lost_tasks=1, replay_tasks=1,
                   first_status=202, replay_status=202)
        self.assertEqual(n.verdict(row), "pending")
        for field in n.CHECKS:
            self.assertEqual(n.verdict(dict(row, **{field: False})), "diff")
        self.assertEqual(n.verdict(dict(row, posts=4)), "diff")
        self.assertEqual(n.verdict(dict(row, poll_ids=1)), "diff")
        for change in (dict(lost_posts=2), dict(replay_tasks=2), dict(first_status=503),
                       dict(lost_tasks=0), dict(replay_status=204)):
            self.assertEqual(n.verdict(dict(row, **change)), "diff")
        for change in ({"posts": True}, {"poll_ids": -1}, {"user": "test"}, {n.CHECKS[0]: 1},
                       {"first_status": 900}, {"lost_tasks": False}):
            with self.assertRaises(ValueError):
                n.verdict(dict(row, **change))

    def test_duplicate_is_visible(self):
        valid = dict(n.blank(), **{k: True for k in n.CHECKS})
        valid.update(posts=3, poll_ids=2, lost_posts=1, lost_tasks=1, replay_tasks=1,
                     first_status=202, replay_status=202)
        arms = {p: {k: valid.copy() for k in n.ACTIONS} for p in n.PRODUCTS}
        bundle = {"plan": n.declaration("a" * 40), "binary": dict.fromkeys(n.PRODUCTS, "0" * 64),
                  "results": arms}
        first, _ = n.table(bundle)
        arms["laiai"]["LYRICS"]["posts"] = 4
        second, _ = n.table(bundle)
        self.assertNotEqual(first["sha256"], second["sha256"])
        self.assertEqual(second["summary"]["laiai"]["LYRICS"]["state"], "diff")
        del arms["new_api"]["MUSIC"]
        with self.assertRaises(ValueError):
            n.table(bundle)

    def test_unique_identity(self):
        self.assertTrue(n.task_id("task-1"))
        for value in ("", None, ["task"], "../task", "http://invalid", "task?x=1"):
            self.assertFalse(n.task_id(value))


if __name__ == "__main__":
    unittest.main()
