import unittest

import task_headers as probe


def example():
    result = {}
    for arm, modes in probe.MODES.items():
        rows = result[arm] = []
        for route in probe.ROUTES:
            ok = 200 if route in ("mj", "ark") else 202
            for mode in modes:
                disabled = mode == "header" and arm == "candidate"
                for i in (1, 2):
                    count = 0 if disabled else (1 if mode == "enabled" else i)
                    rows.append(dict(route=route, mode=mode, step=i, http=422 if disabled else ok,
                                     sends=count, tasks=count, active=count, holds=count, id=not disabled,
                                     repeat=mode == "enabled" and i == 2, retention=mode == "enabled"))
    return result


class HeaderReplay(unittest.TestCase):
    def test_observe_regression_not_just_success_codes(self):
        numbers = probe.summarize(example())
        self.assertEqual(len(numbers), 20)
        self.assertEqual(sum(row["same_id"] for row in numbers), 4)
        self.assertEqual(sum(row["status"] == [422, 422] for row in numbers), 4)

    def test_expect_exact_observed_semantics(self):
        for offset, edit in ((0, dict(active=0)), (2, dict(http=200)), (3, dict(id=True)),
                             (4, dict(retention=False)), (5, dict(repeat=False)),
                             (5, dict(active=2, holds=2, tasks=2, sends=2)), (1, dict(holds=True))):
            data = example()
            data["candidate"][offset].update(edit)
            with self.subTest(edit=edit), self.assertRaises(RuntimeError):
                probe.summarize(data)

    def test_missing_and_reordered_arms(self):
        for mode in ("drop", "swap", "duplicate"):
            data = example()
            if mode == "drop":
                del data["laiai_base"]
            elif mode == "swap":
                data["laiai_base"].reverse()
            else:
                data["candidate"].append(data["candidate"][0])
            with self.subTest(mode=mode), self.assertRaises(RuntimeError):
                probe.summarize(data)
