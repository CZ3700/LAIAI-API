from copy import deepcopy
import unittest

from explicit import base, build_table


def arm():
    rows = []
    for n in base.DRIVERS:
        for case in base.CASES:
            blocked = case in ("unauthorized", "unrouted")
            invalid = case in ("reject", "malformed")
            rows.append(dict(driver=n, scenario=case, http=401 if blocked else 502 if invalid else 200,
                             sends=0 if blocked else 1, registered=True, Path=not blocked, Body=not blocked,
                             Credential=not blocked, Text=not blocked and not invalid, Terminal=not blocked and not invalid))
    return dict(rows=rows, rows_sha256=base.fingerprint(rows))


class IndependentArm(unittest.TestCase):
    def test_does_not_replace_defaults(self):
        defaults = {k: arm() for k in base.ARMS}
        defaults["candidate"]["rows"][0]["Terminal"] = False
        before = deepcopy(defaults)
        text, good = build_table(defaults, arm(), "test")
        self.assertIn("响应不符", text)
        self.assertEqual(21, good)
        self.assertEqual(before, defaults)

    def test_does_not_merge_control_and_positive_failures(self):
        rows = arm()
        rows["rows"][2]["sends"] = 2
        rows["rows"][6]["Body"] = False
        with self.assertRaises(RuntimeError):
            build_table({}, rows, "test")
        rows["rows_sha256"] = base.fingerprint(rows["rows"])
        _, passed = build_table({k: arm() for k in base.ARMS}, rows, "test")
        self.assertEqual(19, passed)
