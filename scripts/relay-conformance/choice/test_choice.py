import unittest

import choice


def fresh():
    return [dict(case=tc["name"], sends=1, status=200 if tc["expected"] else 502, route=True, payload=True,
                 delivered=bool(tc["expected"]), rejected=not tc["expected"], clean=True) for tc in choice.scenarios()]


class ChoiceReports(unittest.TestCase):
    def test_flags(self):
        self.assertEqual(set(choice.classify(fresh()).values()), {"pass"})
        for field in ("route", "payload", "clean", "delivered"):
            rows = fresh()
            rows[1][field] = False
            self.assertEqual(choice.classify(rows)["zero"], field)

    def test_missing_or_repeated(self):
        for changed in (fresh()[1:], fresh() + fresh()[:1], list(reversed(fresh()))):
            with self.assertRaises(RuntimeError):
                choice.classify(changed)
        rows = fresh()
        rows[0]["sends"] = 2
        self.assertEqual(choice.classify(rows)["json"], "dispatch_count")

    def test_ambiguous_is_not_delivery(self):
        rows = fresh()
        rows[4]["delivered"] = True
        with self.assertRaises(RuntimeError):
            choice.classify(rows)
        rows[4].update(delivered=False, rejected=False, status=200)
        self.assertEqual(choice.classify(rows)["multiple"], "rejected")

    def test_bound_inputs(self):
        bundle = {"plan": choice.plan("a" * 40)}
        for arm in choice.ARMS:
            bundle[arm] = dict(sequence=fresh(), isolated=fresh(), binary="2" * 64)
        stats, _ = choice.summary(bundle)
        self.assertEqual(stats["counts"]["sequence"]["candidate"], {"pass": len(fresh())})
        del bundle["candidate"]["isolated"]
        with self.assertRaises(RuntimeError):
            choice.summary(bundle)
        bundle["candidate"]["isolated"] = fresh()
        bundle["plan"]["cases"][1]["out"] = 7
        with self.assertRaises(RuntimeError):
            choice.summary(bundle)
