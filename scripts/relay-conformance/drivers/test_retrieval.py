import copy
import unittest

import retrieval


class RetrievalContract(unittest.TestCase):
    def setUp(self):
        self.items = retrieval.profiles()
        self.rank = next(p for p in self.items if p["id"] == 34)
        self.embed = next(p for p in self.items if p["id"] == 44)

    def row(self, p, kind, direct=False):
        return retrieval.expected(p, kind, direct)

    def test_distinct_operations_and_strict_wires(self):
        self.assertEqual(
            [(p["id"], p["operation"]) for p in self.items],
            [(34, "rerank"), (38, "rerank"), (38, "embeddings"), (44, "embeddings")],
        )
        for p in self.items:
            row = self.row(p, "ok")
            self.assertEqual(retrieval.failures(p, row, False), [])
            self.assertEqual(row["calls"][0]["path"], "/v1/" + p["operation"])
            for key in row["calls"][0]:
                bad = copy.deepcopy(row)
                bad["calls"][0][key] = None
                self.assertIn("wire", retrieval.failures(p, bad, False))
            for field in ("digest", "indices", "valid", "model"):
                self.assertTrue(retrieval.failures(p, dict(row, **{field: None}), False))

    def test_reversed_vectors_and_corruption_are_distinct(self):
        p = self.embed
        raw = self.row(p, "reverse", True)
        self.assertEqual(raw["indices"], [1, 0])
        self.assertEqual(self.row(p, "reverse")["indices"], [0, 1])
        self.assertTrue(retrieval.failures(p, raw, False))
        for profile, kinds in (
            (p, ["missing", "duplicate", "width", "bounds"]),
            (self.rank, ["excess", "duplicate", "document", "bounds"]),
        ):
            seen = set()
            for kind in kinds:
                invalid = self.row(profile, kind, True)
                rejected = self.row(profile, kind)
                seen.add(invalid["digest"])
                self.assertEqual(invalid["status"], 200)
                self.assertEqual(rejected["status"], 502)
                self.assertEqual(len(rejected["calls"]), 1)
                self.assertIn("false_success", retrieval.failures(profile, invalid, False))
                self.assertTrue(retrieval.failures(profile, rejected, True))
            self.assertEqual(len(seen), len(kinds))

    def test_rejection_does_not_dispatch_or_deliver(self):
        for kind in ("unauthorized", "unrouted"):
            p = self.rank
            reject = self.row(p, kind)
            self.assertEqual(reject["calls"], [])
            self.assertIn(
                "wire", retrieval.failures(p, dict(reject, calls=self.row(p, "ok")["calls"]), False)
            )
            self.assertTrue(retrieval.failures(p, dict(reject, indices=[1]), False))

    def test_inventory_is_closed_and_typed(self):
        for direct in (False, True):
            rows = [self.row(p, k, direct) for p in self.items for k in retrieval.cases(p, direct)]
            self.assertEqual(len(retrieval.index(rows, direct)), 26 if direct else 34)
            for changed in (
                rows[:-1],
                rows + [rows[0]],
                [dict(rows[0], status=True), *rows[1:]],
                [dict(rows[0], extra=1), *rows[1:]],
                [dict(rows[0], indices=[False]), *rows[1:]],
            ):
                with self.assertRaises(ValueError):
                    retrieval.index(changed, direct)
