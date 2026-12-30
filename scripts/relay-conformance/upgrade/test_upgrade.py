import copy
import unittest

from run import audit, PHASES, expect, LIMITS, VERSION, BASE, decode


class UpgradeEvidence(unittest.TestCase):
    def setUp(self):
        self.docs = dict(
            schema=VERSION,
            legacy=BASE,
            candidate="c" * 40,
            releases=26,
            binaries=dict(legacy="a" * 64, candidate="b" * 64),
            fixture="a" * 64,
            runner="b" * 64,
            go="go1.26.10",
            postgres="16.14",
            race=True,
            steps=[dict(expect(k), backend=i + 10) for i, k in enumerate(PHASES)],
            wire=[dict(phase=k, method=m, remote=n, outcome=s) for k in PHASES for m, n, s in LIMITS[k]],
        )
        self.docs["steps"][1].update(tables=39, populated=14, rows=151, before="d" * 64, after="d" * 64)

    def check(self, docs):
        return audit(docs, "c" * 40, "a" * 64, "b" * 64, 26)

    def test_contract(self):
        self.assertEqual(
            self.check(self.docs),
            dict(
                legacy_tables=39, legacy_rows=151, accepted=6, captured=5, released=1, posted="45", held="0"
            ),
        )

    def test_rejects_broken_handoff_and_totals(self):
        for phase, key, value in (
            (0, "statuses", []),
            (0, "held", "0"),
            (1, "after", "e" * 64),
            (1, "tables", 0),
            (1, "populated", 0),
            (1, "rows", -1),
            (1, "migrations", 0),
            (1, "backend", 10),
            (2, "captured", 4),
            (2, "held", "0.01"),
            (3, "statuses", ["succeeded"] * 4),
            (4, "versions", [1] * 5),
            (5, "released", True),
            (5, "posted", "46"),
            (5, "versions", [2] * 6),
        ):
            with self.subTest(phase=phase, key=key):
                docs = copy.deepcopy(self.docs)
                docs["steps"][phase][key] = value
                with self.assertRaises(ValueError):
                    self.check(docs)

    def test_rejects_missing_and_extra_wire_events(self):
        for key in ("wire", "steps"):
            for p in range(len(self.docs[key])):
                for dup in (True, False):
                    docs = copy.deepcopy(self.docs)
                    part = docs[key]
                    if dup:
                        part.append(part[p])
                    else:
                        part.pop(p)
                    with self.assertRaises(ValueError):
                        self.check(docs)
        for key, value in (("remote", 9), ("outcome", "failed"), ("method", "DELETE"), ("phase", "enable")):
            docs = copy.deepcopy(self.docs)
            docs["wire"][0][key] = value
            with self.assertRaises(ValueError):
                self.check(docs)

    def test_rejects_mixed_runs(self):
        for key, value in (
            ("candidate", "a" * 40),
            ("legacy", "b" * 40),
            ("go", "go1.15"),
            ("postgres", "13"),
            ("runner", "9" * 64),
            ("fixture", "a" * 63),
            ("race", 1),
            ("releases", 25),
            ("schema", VERSION + "x"),
            ("extra", "value"),
        ):
            docs = copy.deepcopy(self.docs)
            docs[key] = value
            with self.assertRaises(ValueError):
                self.check(docs)

    def test_duplicate_evidence_field(self):
        with self.assertRaises(ValueError):
            decode(b'{"core":{"captured":8,"captured":5}}')
