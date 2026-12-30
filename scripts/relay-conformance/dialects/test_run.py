import unittest

from run import CASES, DRIVERS, validate, verdict


def example(n=11, scenario="history", **changes):
    row = dict(
        driver=n, scenario=scenario, registered=True, http=200, sends=1,
        Path=True, Body=True, Credential=True, Text=True, Terminal=True,
    )
    row.update(changes)
    return row


class LegacyDialects(unittest.TestCase):
    def test_round_trip_requires_every_observation(self):
        self.assertEqual(verdict(example()), "往返通过")
        for field in ("registered", "sends", "Path", "Body", "Credential", "Text", "Terminal"):
            with self.subTest(field=field):
                self.assertNotEqual(verdict(example(**{field: False})), "往返通过")
        for code in (201, 400, 500):
            self.assertNotEqual(verdict(example(http=code)), "往返通过")
        self.assertEqual(verdict(example(sends=2)), "多次派发")

    def test_bad_upstream_does_not_count_if_it_got_the_wrong_request(self):
        for case in ("reject", "malformed"):
            self.assertEqual(verdict(example(scenario=case, http=502)), "可见失败")
            self.assertEqual(verdict(example(scenario=case, http=400, Path=False)), "请求不符")
            self.assertEqual(verdict(example(scenario=case, http=200)), "未返回错误状态")
            self.assertEqual(verdict(example(scenario=case, http=503, sends=0)), "未派发")

    def test_unauthorized_and_unrouted_do_not_allow_any_dispatch(self):
        for case in ("unauthorized", "unrouted"):
            self.assertEqual(verdict(example(scenario=case, http=401, sends=0)), "拒绝且未外发")
            self.assertNotEqual(verdict(example(scenario=case, http=401)), "拒绝且未外发")
        self.assertNotEqual(verdict(example(scenario="unauthorized", http=500, sends=0)), "拒绝且未外发")

    def test_cardinality_and_types(self):
        rows = [example(n, case) for n in DRIVERS for case in CASES]
        validate(rows)
        with self.assertRaises(RuntimeError):
            validate(rows[:-1])
        for bad in (
            rows[1], example(scenario=CASES[0], http=True), example(scenario=CASES[0], sends=False),
            example(scenario=CASES[0], sends=0), example(scenario=CASES[0], registered=False),
            example(scenario=CASES[0], http=500), example(scenario=CASES[0], extra="unchecked"),
        ):
            with self.assertRaises(RuntimeError):
                validate([bad, *rows[1:]])
