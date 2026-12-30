"""Completion timing is distinct from content, billing and the performance gate."""

import unittest
from copy import deepcopy

import evidence


def arrival(ref="a", **overrides):
    client = dict(ref=ref, started=True, written=1, status=200, claimed=True, valid=True,
                  in_window=True, lag_ns=1, headers_ns=2, first_byte_ns=3, first_ns=5,
                  terminal_ns=8, last_byte_ns=7, verified_ns=10, elapsed_ns=11)
    if not overrides.get("started", True):
        client.update({key: 0 for key in client if key.endswith("_ns") and key != "lag_ns"})
    return client | overrides


class CompletionWindows(unittest.TestCase):
    def counts(self, *clients, jobs=None, cutoff=22, elapsed=50):
        if jobs is None:
            jobs = [dict(ref=c["ref"], at_ns=10) for c in clients]
        return evidence.completion_counts(jobs, clients, cutoff, elapsed)

    def test_non_overlapping_outcomes_keep_all_offers(self):
        rows = [
            arrival(),
            arrival("b", in_window=False, elapsed_ns=39),
            arrival("c", started=False, written=0, valid=False, claimed=False,
                    status=0, in_window=False, elapsed_ns=0, error="driver_saturated"),
            arrival("d", valid=False, claimed=False, written=0, status=0, error="transport"),
            arrival("e", valid=False, claimed=False, status=503, error="http"),
            arrival("f", valid=False, error="invalid_json"),
        ]
        before = deepcopy(rows)
        counts = self.counts(*reversed(rows))
        self.assertEqual(counts, dict(on_time=1, late_valid=1, not_started=1,
                                      no_response=1, http_error=1, invalid_content=1))
        self.assertEqual(sum(counts.values()), len(rows))
        self.assertEqual(before, rows)

    def test_deadline_and_drain_boundaries(self):
        self.assertEqual(self.counts(arrival(), elapsed=22)["on_time"], 1)
        self.assertIsNone(self.counts(arrival(elapsed_ns=12)))
        self.assertIsNone(self.counts(arrival(elapsed_ns=40, in_window=False)))
        self.assertIsNone(self.counts(arrival(lag_ns=12, in_window=False)))
        self.assertIsNone(self.counts(arrival(), elapsed=21))
        # Elapsed is sampled before in_window. The second read can cross cutoff.
        self.assertEqual(self.counts(arrival(in_window=False))["late_valid"], 1)

    def test_matching_by_registered_reference(self):
        jobs = [dict(ref="a", at_ns=10), dict(ref="b", at_ns=2)]
        self.assertEqual(2, self.counts(arrival("b", elapsed_ns=19), arrival(), jobs=jobs)["on_time"])
        self.assertIsNone(self.counts(arrival(), jobs=jobs))
        self.assertIsNone(self.counts(arrival(), arrival(), jobs=jobs))
        self.assertIsNone(self.counts(arrival("a"), arrival("c"), jobs=jobs))
        self.assertIsNone(self.counts(arrival("a"), arrival("a")))

    def test_contradictory_completion_is_not_delivery(self):
        for on_time in (True, False):
            for field, value in (("written", 0), ("status", 503), ("error", "timeout"),
                                 ("claimed", False), ("started", False), ("written", 2),
                                 ("canceled_ns", 11), ("canceled_ns", False), ("started", 1), ("status", 200.0),
                                 ("valid", "true"), ("in_window", 1)):
                with self.subTest(on_time=on_time, field=field):
                    row = arrival(in_window=on_time)
                    row[field] = value
                    self.assertIsNone(self.counts(row))

    def test_verification_follows_terminal_and_last_byte(self):
        for field, value in (("headers_ns", 0), ("first_ns", 2), ("first_byte_ns", 1),
                             ("last_byte_ns", 11), ("last_byte_ns", 2), ("terminal_ns", 4),
                             ("verified_ns", 7), ("verified_ns", 12), ("lag_ns", -1),
                             ("terminal_ns", 7.5), ("elapsed_ns", True)):
            with self.subTest(field=field):
                self.assertIsNone(self.counts(arrival(in_window=False, **{field: value})))
        row = arrival(in_window=False)
        del row["verified_ns"]
        self.assertIsNone(self.counts(row))
        self.assertEqual(1, self.counts(arrival(last_byte_ns=9))["on_time"])

    def test_unstarted_offer_has_no_write_or_response(self):
        unsent = arrival(started=False, written=0, status=0, valid=False, claimed=False,
                         elapsed_ns=0, in_window=False, error="driver_late")
        for bad in (dict(written=1), dict(status=503), dict(claimed=True), dict(in_window=True),
                    dict(headers_ns=2), dict(written=True)):
            with self.subTest(bad=bad):
                self.assertIsNone(self.counts(unsent | bad))
        self.assertEqual(1, self.counts(unsent)["not_started"])

    def test_registration_version_checked_before_opening_captures(self):
        import run
        for version in (None, 1, "unknown"):
            with self.subTest(version=version), self.assertRaisesRegex(ValueError, "completion observation"):
                run.pair_summary(None, {}, {}, {"completion_observation": version}, {})

    def test_separate_counts_for_timed_and_warm_windows(self):
        jobs = [dict(ref="a", at_ns=10)]
        warm = [dict(ref="b", at_ns=10)]
        block = dict(jobs=jobs, warm=warm, inject_ns=18, grace_ns=4, warm_ns=20)
        clocks = dict(client_elapsed_ns=22, warm_actual_ns=22)
        measured = [arrival()]
        pre = [arrival("b", in_window=False)]
        before = deepcopy((block, clocks, measured, pre))
        stats, missing = {}, []
        evidence.capture_completions(stats, missing, block, clocks, measured, pre)
        self.assertEqual([], missing)
        self.assertEqual(1, stats["completion"]["on_time"])
        self.assertEqual(0, stats["completion"]["late_valid"])
        self.assertEqual(0, stats["warm_completion"]["on_time"])
        self.assertEqual(1, stats["warm_completion"]["late_valid"])
        self.assertEqual(before, (block, clocks, measured, pre))
        bad = [arrival("b", in_window=False, claimed=False)]
        evidence.capture_completions(stats, missing, block, clocks, measured, bad)
        self.assertEqual(["warm-up: inconsistent client completion"], missing)
        self.assertEqual(1, stats["completion"]["on_time"])
        self.assertIsNone(stats["warm_completion"])

    def test_repeated_window_without_warmup(self):
        block = dict(jobs=[dict(ref="a", at_ns=10)], warm=[], inject_ns=20, grace_ns=2, warm_ns=0)
        stats, missing = {}, []
        evidence.capture_completions(stats, missing, block, dict(client_elapsed_ns=50),
                                     [arrival(verified_ns=31, in_window=False)], [])
        self.assertEqual(["inconsistent client completion"], missing)
        self.assertIsNone(stats["completion"])
        self.assertNotIn("warm_completion", stats)
