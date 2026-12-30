import unittest

import migration


class MigrationTest(unittest.TestCase):
    def test_names_do_not_prove_legacy_wire_compatibility(self):
        for old, current, name in ((15, 46, "baidu"), (16, 26, "zhipu")):
            with self.subTest(old=old):
                operation = "chat/" + name
                self.assertEqual(migration.binding(current, operation), name)
                self.assertEqual(migration.binding(old, migration.OUTSIDE), "")
                with self.assertRaises(ValueError):
                    migration.binding(old, operation)
                with self.assertRaises(ValueError):
                    migration.binding(current, migration.OUTSIDE)
                with self.assertRaises(ValueError):
                    migration.binding(current, "chat/openai")

    def test_by_operation_not_registration_name(self):
        for code, operation, provider in [
            (18, "spark/spark_ws", "spark_ws"),
            (35, "chat/advanced_custom", "advanced_custom"),
            (35, "video/hailuo/MiniMax-Hailuo-2.3", "hailuo"),
            (48, "video/xai/grok-imagine-video", "xai_video"),
            (51, "video/jimeng/jimeng_vgfm_t2v_l20", "jimeng_gateway"),
            (54, "video/doubao/doubao-seedance-1-0-pro-250528", "volcengine"),
            (37, "scoped/dify_chat", "dify_chat"),
        ]:
            self.assertEqual(migration.binding(code, operation), provider)
        for code, operation in [(55, "video/hailuo/m"), (21, "chat/openai"), (0, "chat/unknown"),
                                (61, "chat/openai"), (12, "unrecognized/x")]:
            with self.assertRaises(ValueError):
                migration.binding(code, operation)

    def test_receipt_is_not_confirmed_by_a_percentage(self):
        self.assertEqual(migration.verdict("13/13"), "本组满足")
        self.assertEqual(migration.verdict("met=15"), "本组满足")
        self.assertEqual(migration.verdict("8/11"), "有差异")
        self.assertEqual(migration.verdict("diff=5 pass=9 pending=3"), "有差异及待核对")
        for value in ("pass=13 pending=4", "met=7 unconfirmed=1", "pending"):
            self.assertEqual(migration.verdict(value), "待核对")
        for value in ("14/13", "0/0", "partial", "", "wrong=1", "met=0"):
            with self.assertRaises(ValueError):
                migration.verdict(value)

    def test_inventory_names_and_completeness(self):
        ops = [{"编号": "21", "标签": "AIProxyLibrary", "操作和配置": migration.OUTSIDE,
                "候选": "—", "参考或未评估原因": "未测"}]
        inventory = [{"类型": "21", "参考驱动": "AIProxyLibrary", "参考通用适配器": "",
                      "数字平台任务插件": "", "本地候选": ""}]
        self.assertEqual(migration.check(inventory, ops)[21]["本地候选"], "")
        for labels, evidence in [(inventory + inventory, ops), (inventory, ops * 2), (inventory, []),
                                  ([], ops), (inventory, [dict(ops[0], 标签="AIProxy")]),
                                  ([dict(inventory[0], 参考通用适配器="openai")], ops)]:
            with self.assertRaises(ValueError):
                migration.check(labels, evidence)

    def test_text_modes_do_not_inflate_driver_count(self):
        drivers = {61: {"参考驱动": "Task Plugin", "参考通用适配器": "", "数字平台任务插件": ""}}
        counts = {"candidate": {"pass": 8, "dispatch": 3}, "new_api": {"pass": 4, "client": 7}}
        isolated = dict(counts, candidate={"pass": 11})
        totals, table = migration.render(drivers, [], {"sequence": counts, "isolated": isolated})
        self.assertEqual(totals, {"有差异": 1, "本组满足": 1})
        self.assertIn("stream.sequence\t签名声明式文本映射\t8/11\t4/11", table)
        self.assertIn("stream.isolated\t签名声明式文本映射\t11/11\t4/11", table)
        with self.assertRaises(ValueError):
            migration.render(drivers, [], {"sequence": counts})
        with self.assertRaises(ValueError):
            migration.render(drivers, [], {"sequence": counts, "isolated": dict(isolated, new_api={"pass": 10})})
