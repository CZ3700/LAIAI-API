import unittest

import join


class JoinTest(unittest.TestCase):
    def test_partial_outcomes_cannot_be_dropped_or_repeated(self):
        example = ("lost", "unconfirmed", "difference", False, False)
        totals, detail = join.pairs_table({"video": [example]})
        self.assertIn("lost\tunconfirmed\tdifference", detail)
        self.assertEqual(totals["video"]["neither_met"], 1)
        with self.assertRaises(ValueError):
            join.pairs_table({"video": [example, example]})

    def test_direction_requires_paired_results(self):
        tests = [(False, True), (True, True), (False, False), (True, False), (True, False)]
        self.assertEqual(join.paired(tests),
                         {"both_met": 1, "reference_only": 1, "candidate_only": 2, "neither_met": 1})
        for bad in ([], [(True, None)], [(1, True)]):
            with self.assertRaises(ValueError):
                join.paired(bad)

    def test_no_duplicate_credit_for_one_label(self):
        rows = [
            join.row(48, "chat/xai", "5/5", "5/5"),
            join.row(48, "video/xai", "met=7 unconfirmed=1", "met=2 difference=6"),
        ]
        stats = join.coverage({48: "xAI", 0: "Unknown", 57: "Subscription"}, rows)
        self.assertEqual(stats, {"observed": [48], "outside": [0, 57], "pairs": 2})
        with self.assertRaises(ValueError):
            join.coverage({48: "xAI"}, rows + rows)

    def test_missing_reference_not_a_comparison(self):
        for val in ("", None, "本组未测"):
            with self.assertRaises(ValueError):
                join.row(56, "replicate", "met=15", val)
        with self.assertRaises(ValueError):
            join.coverage({1: "OpenAI"}, [join.row(0, "unknown", "1/1", "1/1")])

    def test_counts_preserve_pending_and_partial(self):
        self.assertEqual(join.tally({"pass": 13, "pending": 4, "diff": 0}, 17), "pass=13 pending=4")
        for record in ({"met": 16}, {"met": 17, "diff": False}, {"met": 18, "diff": -1}):
            with self.assertRaises(ValueError):
                join.tally(record, 17)

    def test_split_column_without_cross_credit(self):
        rows = join.ordinary(38, "embeddings/jina · rerank/jina", "9/9 · 8/8", "4/9 · 4/8")
        self.assertEqual(rows, [(38, "embeddings/jina", "9/9", "4/9"), (38, "rerank/jina", "8/8", "4/8")])
        for b in ("4/9", "4/9 · 4/9", "4/9 · 9/8", "0/9 · 1/0"):
            with self.assertRaises(ValueError):
                join.ordinary(38, "a · b", "9/9 · 8/8", b)

    def test_pin_all_sources(self):
        rev = "a" * 40
        join.bind({"candidate": rev, "new_api": join.REFERENCE}, rev, "new_api")
        for invalid in ({"candidate": rev}, {"candidate": rev, "reference": "0" * 40},
                        {"candidate": "b" * 40, "reference": join.REFERENCE}):
            with self.assertRaises(ValueError):
                join.bind(invalid, rev)

    def test_pending_actions_are_not_credited_as_delivered(self):
        self.assertEqual(join.action({"state": "pending", "failed": []}), "pending")
        self.assertEqual(join.action({"state": "diff", "failed": ["lost_receipt", "replay"]}),
                         "diff(lost_receipt,replay)")
        with self.assertRaises(ValueError):
            join.action({"state": "pending", "failed": ["replay"]})


if __name__ == "__main__":
    unittest.main()
