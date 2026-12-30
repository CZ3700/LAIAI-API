import unittest
from copy import deepcopy

from bindings import contract, tally, render
from test_explicit import arm, base


def missing(code, label, name):
    return {"编号": str(code), "参考标签": label, "参考通用驱动": name,
            "操作和配置": "未列为双端观测", "本轮实测绑定": "—", "候选": "—", "参考": "—"}


class DialectBindingsTests(unittest.TestCase):
    def setUp(self):
        self.rows = [missing(11, "PaLM", "palm"), missing(15, "Baidu", "baidu"), missing(16, "Zhipu", "zhipu")]
        self.summary = {"labels": 60, "unpaired": [0, 11, 15, 16, 21, 57]}

    def test_separates_current_and_legacy_and_counts_labels_once(self):
        self.rows.append({"编号": "46", "参考标签": "BaiduV2", "操作和配置": "chat/baidu"})
        before = deepcopy(self.rows)
        self.assertEqual(contract(self.summary, self.rows), [0, 21, 57])
        self.assertEqual(before, self.rows)
        default = arm()["rows"]
        default[0]["Terminal"] = False
        default[3]["http"] = 404
        profiles = {key: arm()["rows"] for key in (*base.ARMS, "explicit")}
        profiles["candidate"] = default
        counts = tally(profiles)
        self.assertEqual(counts["candidate"][11], [2, 3])
        self.assertEqual(counts["explicit"][11], [3, 4])
        output = render(counts)
        self.assertEqual(len(output.splitlines()), 4)
        self.assertEqual(output.count("openai_chat_to_wenxin_rpc"), 1)
        self.assertIn("2/3", output)
        self.assertIn("3/4", output)

    def test_refuses_other_label_or_already_paired_operation(self):
        for field, replacement in [("编号", "46"), ("参考通用驱动", "zhipu"), ("参考标签", "Zhipu4"),
                                   ("候选", "5/5"), ("本轮实测绑定", "baidu"), ("操作和配置", "chat/baidu")]:
            rows = deepcopy(self.rows)
            rows[1][field] = replacement
            with self.subTest(field=field), self.assertRaises(ValueError):
                contract(self.summary, rows)
        with self.assertRaises(ValueError):
            contract(self.summary, self.rows + self.rows[:1])
        with self.assertRaises(ValueError):
            contract(dict(self.summary, unpaired=[0, 11, 16, 21, 57]), self.rows)

    def test_all_four_profiles_must_be_complete(self):
        profiles = {key: arm()["rows"] for key in base.ARMS}
        with self.assertRaises(ValueError):
            tally(profiles)
        with self.assertRaises(RuntimeError):
            tally(dict(profiles, explicit=arm()["rows"][:-1]))
