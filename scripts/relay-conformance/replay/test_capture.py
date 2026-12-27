"""Failure controls for persistent short-window evidence."""

from copy import deepcopy
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest

from build import ARMS
from cluster import preserve_record
from evidence import lines, validate_sessions


class SessionControls(unittest.TestCase):
    def test_raw_archive_round_trip(self):
        with TemporaryDirectory() as folder:
            dest = Path(folder) / "evidence.jsonl"
            src = Path(folder) / "input.jsonl"
            records = [{"ref": str(i), "a": i} for i in range(10)]
            src.write_text("".join(json.dumps(r) + "\n" for r in records))
            preserve_record(src, dest, True)
            self.assertFalse(src.exists())
            self.assertTrue(Path(str(dest) + ".gz").is_file())
            self.assertEqual(lines(dest), records)
            dest.write_text('{"ref":"conflict"}\n')
            self.assertRaises(ValueError, lines, dest)

    def pair(self, seq, stock):
        peers = {}
        for n, arm in enumerate(ARMS):

            def marker(stage):
                return {"marker": f"{stage}-{seq}", "units": dict.fromkeys("ABCD", stock)}

            start = seq * 100 + n * 20
            peers[arm] = dict(
                missing=[],
                stats=dict(
                    warm_offers=0,
                    balances=[marker(stage) for stage in ("pre", "begin", "end")],
                    window=dict(
                        sequence=seq,
                        open_ns=start,
                        closed_ns=start + 10,
                        processes=list(range(6 * n + 1, 6 * n + 7)),
                    ),
                ),
            )
        return peers

    def test_continuous_budget_and_processes(self):
        prior = self.pair(0, 100)
        for item in prior.values():
            item["stats"]["balances"][-1]["units"] = dict.fromkeys("ABCD", 80)
        current = self.pair(1, 80)

        def check(peers):
            validate_sessions(peers, ARMS, {"mode": "short-study", "nodes": 1}, prior)
            return any(x["missing"] for x in peers.values())

        self.assertFalse(check(current))
        self.assertTrue(check(self.pair(1, 100)))
        bad = deepcopy(current)
        bad["new_api"]["stats"]["window"]["processes"][1] = 500
        self.assertTrue(check(bad))
        bad = deepcopy(current)
        bad["laiai_base"]["stats"]["window"]["open_ns"] = 102
        self.assertTrue(check(bad))


if __name__ == "__main__":
    unittest.main()
