import unittest

import mj


def good():
    return dict(name="imagine", posts=1, gets=0, exact=True, http=200, code=1, local=True,
                pending=False, confirmed=True, owner=True, owner_id=True, no_status=False, separate=True, clean=True)


class MidjourneyTests(unittest.TestCase):
    def test_replay(self):
        self.assertEqual(mj.judge(good()), "pass")
        for changes in (dict(posts=0), dict(posts=2), dict(gets=2), dict(owner=False),
                        dict(separate=False), dict(local=False), dict(pending=True),
                        dict(confirmed=False), dict(exact=False), dict(clean=False),
                        dict(http=503), dict(code=4)):
            with self.subTest(**changes):
                self.assertEqual(mj.judge(dict(good(), **changes)), "diff")

    def test_pending_is_not_success(self):
        row = dict(good(), name="missing_id", http=202, code=22, pending=True, confirmed=False)
        self.assertEqual(mj.judge(row), "pending")
        self.assertEqual(mj.judge(dict(row, pending=False)), "diff")
        self.assertEqual(mj.judge(dict(row, separate=False)), "diff")
        self.assertEqual(mj.judge(dict(row, name="queued")), "diff")
        self.assertEqual(mj.judge(dict(good(), name="missing_id")), "diff")
        self.assertEqual(mj.judge(dict(good(), name="missing_id", local=False)), "diff")

    def test_refusals(self):
        row = dict(good(), name="refused", code=24, local=False, owner=False, owner_id=False, separate=False, confirmed=False)
        self.assertEqual(mj.judge(row), "pass")
        self.assertEqual(mj.judge(dict(row, name="unauthorized", posts=0, http=401)), "pass")
        for changes in (dict(name="unauthorized", http=401), dict(posts=0),
                        dict(code=1), dict(http=500), dict(local=True)):
            self.assertEqual(mj.judge(dict(row, **changes)), "diff")

    def test_status_missing(self):
        row = dict(good(), owner=False, no_status=True)
        self.assertEqual(mj.judge(row), "status_missing")
        for changes in (dict(owner_id=False), dict(separate=False), dict(confirmed=False),
                        dict(name="missing_id"), dict(http=503), dict(owner=True)):
            self.assertEqual(mj.judge(dict(row, **changes)), "diff")

    def test_decline_vs_pending(self):
        row = dict(good(), name="fast_full", code=23, local=False, owner=False,
                   owner_id=False, separate=False, confirmed=False)
        self.assertEqual(mj.judge(row), "pass")
        self.assertEqual(mj.judge(dict(row, code=4)), "diff")
        self.assertEqual(mj.judge(dict(row, name="full_with_id")), "diff")
        for name in ("full_with_id", "fast_missing_id", "full_positive_header"):
            pending = dict(good(), name=name, pending=True, confirmed=False, http=202, code=22)
            self.assertEqual(mj.judge(pending), "pending")
            self.assertEqual(mj.judge(dict(pending, pending=False)), "diff")

    def test_manifest(self):
        import copy
        bundle = {"plan": mj.make_plan("a" * 40),
                  "observed": {arm: [dict(good(), name=name) for name in mj.CASES] for arm in mj.ARMS}}
        original, table = mj.summary(bundle)
        self.assertEqual(len(table.splitlines()), len(mj.CASES) + 1)
        altered = copy.deepcopy(bundle)
        altered["observed"]["configured"][0]["posts"] = 3
        self.assertNotEqual(mj.summary(altered)[0], original)
        altered["plan"]["cases"][0]["code"] = 23
        with self.assertRaises(RuntimeError):
            mj.summary(altered)
        del bundle["observed"]["new_api_5"]
        with self.assertRaises(RuntimeError):
            mj.summary(bundle)

    def test_duplicate_keys(self):
        with self.assertRaises(RuntimeError):
            mj.parse(b'{"posts":2,"posts":1}')

    def test_invalid_observations(self):
        for changes in (dict(posts=True), dict(owner=1), dict(exact=None), dict(name="unknown"),
                        dict(unsafe="payload"), dict(http=999), dict(code="1"), dict(gets=-1)):
            with self.assertRaises(RuntimeError):
                mj.judge(dict(good(), **changes))
        with self.assertRaises(RuntimeError):
            mj.classify([good(), good()])
        with self.assertRaises(RuntimeError):
            mj.classify([good()] * len(mj.CASES))


if __name__ == "__main__":
    unittest.main()
