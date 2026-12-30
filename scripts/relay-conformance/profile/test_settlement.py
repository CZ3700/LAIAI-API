import copy
import unittest

from settlement import summarize_block, total


class Reconcile(unittest.TestCase):
    def setUp(self):
        self.snapshot = dict(accounts=1, active=1, balance_spent=10, captured=1, entries=1, held=50,
                             journal_spent=10, key_spent=20, keys=1, overage=0, reserved_spent=10)
        self.node = [dict(kind="summary", settlement=self.snapshot, drops=1),
                     dict(kind="attempt_summary", drops=2)]
        self.first = copy.deepcopy(self.node) + [dict(kind="ingress", ref="a", request_id="x", status=500)]
        self.second = copy.deepcopy(self.node) + [dict(kind="ingress", ref="b", request_id="y", status=200),
                    dict(kind="transport", ref="b"), dict(kind="invocation", request_id="y"),
                    dict(kind="attempt", request_id="y")]
        self.clients = [dict(ref="a", status=500), dict(ref="b", status=200)]
        self.origin = [dict(ref="b")]

    def test_independent_database_but_cumulative_counters(self):
        row = summarize_block([self.first, self.second], self.clients, self.origin)
        self.assertEqual((row["drops"], row["attempt_drops"]), (2, 4))
        self.assertEqual(row["http_errors_without_send"], 1)
        self.assertEqual(row["ingress_without_log"], 1)
        self.assertEqual(row["key_delta"], 10)
        result = total({"one": [row, row, row], "two": [row, row]})
        self.assertEqual(result["active"], 2)
        self.assertEqual(result["drops"], 4)
        self.assertEqual(result["attempt_drops"], 8)
        self.assertEqual(result["ingress_without_log"], 5)
        self.assertEqual(result["key_delta"], 20)

    def test_disagreeing_observations_rejected(self):
        self.first[0]["settlement"]["held"] += 1
        with self.assertRaises(RuntimeError):
            summarize_block([self.first, self.second], self.clients, self.origin)
        with self.assertRaises(RuntimeError):
            summarize_block([self.first + self.first], self.clients, self.origin)

    def test_reset_counter_cannot_be_treated_as_a_delta(self):
        row = summarize_block([self.first, self.second], self.clients, self.origin)
        with self.assertRaises(RuntimeError):
            total({"g": [row, dict(row, drops=0)]})
