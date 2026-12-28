import copy
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import cpu_pair as pair


def sample():
    return dict(exit=0, server=[4, 5], background=[4, 5], postgres=[0, 1],
                elapsed=80.0, background_cpu=100.0,
                progress=list(range(100, 1001, 100)), failures=[],
                totals=dict(rounds=1000, paired=1000, streams=2000, complete_stream_frames=1000000,
                            native=1000, dispatches=3000, exact=3000, drift=0, Holds=3000,
                            Active=0, Captures=3000, Attempts=3000, Logs=3000, Successes=3000, Mismatches=0),
                partial_frames=0, releases=0, problems=dict(Interrupted=0, Timeout=0, Partial=0,
                                               Failed=0, Invalid=0, Unavailable=0))


class TestCpuPair(unittest.TestCase):
    def test_released_503_requires_matching_rows_and_still_fails(self):
        row = sample()
        row.update(exit=1, releases=3, failures=[
            dict(round=7, lane=1, verdict="http-503", sends=0),
            dict(round=7, lane=0, verdict="http-503", sends=0),
            dict(round=8, lane=1, verdict="http-503", sends=0),
            dict(round=9, lane=1, verdict="invalid", sends=1)])
        row["totals"].update(paired=998, streams=1996, complete_stream_frames=998000, dispatches=2997,
                             exact=2997, Captures=2997, Attempts=2997, Successes=2996, Mismatches=3)
        row["problems"].update(Interrupted=4, Timeout=1, Partial=1)
        result = pair.verdict(row, "shared")
        self.assertFalse(result["passed"])
        self.assertEqual((result["releases"], result["paired"], result["partial"]), (3, 998, 1))
        for key in ("paired", "Attempts", "Captures", "Mismatches", "Successes", "Holds", "Logs", "exact", "Active"):
            changed = copy.deepcopy(row)
            changed["totals"][key] += 1
            with self.assertRaises(ValueError):
                pair.verdict(changed, "shared")
        for key, value in (("releases", 2), ("exit", 0)):
            with self.assertRaises(ValueError):
                pair.verdict({**row, key:value}, "shared")
        for key, value in (("verdict", "http-429"), ("sends", 1), ("lane", 2)):
            changed = copy.deepcopy(row)
            changed["failures"][0][key] = value
            with self.assertRaises(ValueError):
                pair.verdict(changed, "shared")

    def test_counters_include_client_http_status(self):
        valid = "extension_pressure_test.go:400: round=8 lane=1 verdict=http-503 sends=0"
        self.assertEqual(pair.counters("\n".join((valid, valid.replace("http-503", "http-503-arbitrary")))), [valid])

    def test_width_and_contention_are_independent(self):
        modes = ("shared", "wide_separate", "wide_shared", "separate")
        order = modes + modes[::-1]
        self.assertEqual(pair.WIDTH_ORDER, order)
        rows = []
        for mode in order:
            row = sample()
            if mode.startswith("wide_"):
                row["server"] = [2, 3, 4, 5]
            if mode.endswith("separate"):
                row["background"] = [6, 7]
            rows.append(row)
        trial = pair.compare(rows, order)
        self.assertTrue(trial["passed"])
        self.assertEqual([t["mode"] for t in trial["trials"]], list(order))
        for i in range(8):
            for key in ("server", "background"):
                changed = copy.deepcopy(rows)
                cpus = changed[i][key]
                changed[i][key] = [4, 5] if cpus != [4, 5] else [2, 3, 4, 5]
                with self.assertRaises(ValueError):
                    pair.compare(changed, order)
        with self.assertRaises(ValueError):
            pair.compare(rows, pair.ORDER)
        with self.assertRaises(ValueError):
            pair.compare(rows[:1], order[:1])

    def test_unavailable_worker_stays_distinct_from_timeout(self):
        row = sample()
        row.update(exit=1, failures=[dict(round=3, lane=1, verdict="invalid", sends=1)],
                   partial_frames=7)
        row["totals"].update(streams=1999, complete_stream_frames=999500, Successes=2999)
        row["problems"].update(Interrupted=1, Partial=1, Unavailable=1)
        result = pair.verdict(row, "shared")
        self.assertFalse(result["passed"])
        self.assertEqual((result["partial"], result["unavailable"], result["timeouts"]), (1, 1, 0))

    def test_order_and_placement(self):
        rows = [sample() for _ in range(4)]
        for i in (1, 2):
            rows[i]["background"] = [6, 7]
        self.assertTrue(pair.compare(rows)["passed"])
        for change in (rows[1:], rows[::-1] + rows[:1], [rows[1], rows[0], *rows[2:]]):
            with self.assertRaises(ValueError):
                pair.compare(change)
        for k, v in (("server", [6, 7]), ("postgres", [0]), ("background_cpu", 0),
                     ("elapsed", 0), ("background_cpu", float("nan")), ("progress", [1000])):
            altered = copy.deepcopy(rows)
            altered[0][k] = v
            with self.assertRaises(ValueError):
                pair.compare(altered)

    def test_timeout_is_not_a_delivery(self):
        row = sample()
        row.update(exit=1, failures=[dict(round=1, lane=0, verdict="invalid", sends=1)], partial_frames=49)
        row["totals"].update(streams=1999, complete_stream_frames=999500, Successes=2999)
        row["problems"].update(Interrupted=1, Timeout=1, Partial=1)
        result = pair.verdict(row, "shared")
        self.assertFalse(result["passed"])
        self.assertEqual(result["timeouts"], 1)
        self.assertEqual(result["delivered_frames"], 999549)
        with self.assertRaises(ValueError):
            pair.verdict({**row, "exit": 0}, "shared")
        with self.assertRaises(ValueError):
            pair.verdict({**row, "failures": []}, "shared")

    def test_cross_checks(self):
        for k in sample()["totals"]:
            row = sample()
            row["totals"][k] += 1
            with self.assertRaises(ValueError):
                pair.verdict(row, "shared")
        for k in sample()["problems"]:
            row = sample()
            row["problems"][k] += 1
            with self.assertRaises(ValueError):
                pair.verdict(row, "shared")

    def test_multiple_or_incomplete_counters(self):
        for raw in ("", "rounds=1000\nrounds=1000", "completed 1000 rounds"):
            with self.assertRaises(ValueError):
                pair.observations(raw)

    def test_extracts_only_counters(self):
        source = sample()
        values = source["totals"]
        totals = " ".join(f"{k}={v}" for k, v in values.items() if k.islower())
        counts = " ".join(f"{k}:{v}" for k, v in values.items() if not k.islower())
        issues = " ".join(f"{k}:{v}" for k, v in source["problems"].items())
        raw = [f"completed {n} rounds" for n in source["progress"]]
        raw.extend([totals + " counters={" + counts + "}", "validated frames on partial streams=0",
                    "verified undelivered releases=0",
                    "interruption diagnostics={" + issues + "}", "unrelated client log"])
        kept = pair.counters("\n".join("    extension_pressure_test.go:42: " + line for line in raw))
        self.assertEqual(len(kept), 14)
        parsed = pair.observations("\n".join(kept))
        self.assertEqual(parsed, {k: source[k] for k in parsed})
        with self.assertRaises(ValueError):
            pair.observations("\n".join(kept + kept[-1:]))
