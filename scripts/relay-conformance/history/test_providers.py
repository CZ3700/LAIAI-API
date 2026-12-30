import copy
import json
import unittest

import providers as p


class ProviderPreflight(unittest.TestCase):
    def setUp(self):
        def result(name, builtin, adapter="relay.openaiAdapter", registered=True):
            return {"name": name, "builtin": builtin, "listed": registered, "task_only": False,
                    "metadata": "a"*64, "default_url": "b"*64, "adapters": {c: adapter for c in p.COMMON}}
        self.before = [result("openai", True), result(p.UNKNOWN, False, registered=False)]
        self.after = copy.deepcopy(self.before)
        self.after[1]["adapters"][""] = "relay.unavailableAdapter"
        self.after.append(result("coze_chat", True, "*relay.cozeChatAdapter"))
        for alias in p.ALIASES:
            self.before.append(result(alias, False, registered=False))
            self.after.append(result(alias, True, registered=False))
        self.scan = p.compare(self.before, self.after)

    @staticmethod
    def channel(number, provider="openai", converter="", state="builtin"):
        return dict(id=number, provider=provider, converter=converter, resolution=state)

    def test_legacy_selection_must_be_identical(self):
        self.assertTrue(self.scan["preserved"])
        self.assertEqual(["coze_chat"], self.scan["added"])
        for key, value in [("task_only", True), ("listed", False), ("builtin", False),
                           ("metadata", "b"*64), ("default_url", "d"*64)]:
            changed = copy.deepcopy(self.after)
            changed[0][key] = value
            self.assertFalse(p.compare(self.before, changed)["preserved"], key)
        for key in p.COMMON:
            changed = copy.deepcopy(self.after)
            changed[0]["adapters"][key] = "relay.anotherAdapter"
            self.assertFalse(p.compare(self.before, changed)["preserved"])
        self.assertFalse(p.compare(self.before, self.after[1:])["preserved"])
        self.assertRaises(ValueError, p.compare, self.before, self.after + self.after[:1])

    def test_whole_channel_snapshot(self):
        rows = [
            dict(id=4, scope="platform", provider="openai", converter=""),
            dict(id=8, scope="organization", provider="coze_chat", converter="none"),
            dict(id=11, scope="organization", provider="custom-company", converter=""),
            dict(id=21, scope="organization", provider="unlisted-explicit", converter="none"),
        ]
        doc = dict(version=1, platform=1, organization=3, rows=rows)
        report = p.review_snapshot(self.scan, doc)
        self.assertEqual(2, report["review"])
        self.assertEqual({"platform": 0, "organization": 2}, report["review_by_scope"])
        self.assertEqual({"registered": 1, "name_collision": 1, "declare_protocol": 1, "explicit": 1},
                         report["counts"])
        self.assertNotIn("company", json.dumps(report))
        self.assertEqual({"id": 8, "scope": "organization", "action": "name_collision"}, report["rows"][1])
        self.assertEqual(0, p.review_snapshot(self.scan, dict(version=1, platform=0, organization=0, rows=[]))["review"])
        for changed in (
            dict(rows=rows[:-1]), dict(rows=list(reversed(rows))), dict(platform=True), dict(version=True),
            dict(organization=False), dict(platform=4, organization=0), dict(extra="unknown"),
            dict(rows=[dict(rows[0], id=True), *rows[1:]]), dict(rows=[rows[0], rows[0], *rows[2:]]),
            dict(rows=[dict(rows[0], owner_org_id=31), *rows[1:]]),
            dict(rows=[dict(rows[0], scope="unknown"), *rows[1:]]),
            dict(rows=[dict(rows[0], credential="placeholder"), *rows[1:]]),
            dict(rows=[dict(rows[0], provider=""), *rows[1:]]),
            dict(rows=[dict(rows[0], converter=False), *rows[1:]]),
        ):
            with self.assertRaises(ValueError):
                p.review_snapshot(self.scan, dict(doc, **changed))
        with self.assertRaises(ValueError):
            p.review_snapshot(dict(self.scan, preserved=False), doc)

    def test_unknown_and_compatibility_aliases(self):
        for index in (1, 3):
            changed = copy.deepcopy(self.after)
            changed[index]["adapters"][""] = "relay.anotherAdapter"
            self.assertFalse(p.compare(self.before, changed)["preserved"])
        changed = copy.deepcopy(self.after)
        changed[1]["adapters"]["none"] = "relay.anotherAdapter"
        self.assertFalse(p.compare(self.before, changed)["preserved"])

    def test_inventory_does_not_print_custom_labels(self):
        rows = [self.channel(1), self.channel(2, "private-team", "none", "explicit_compatibility"),
                self.channel(3, "private-team", "", "signed_or_explicit_protocol"),
                self.channel(4, "coze_chat"), self.channel(5, "openai_compat"),
                self.channel(6, "openai", "unexpected", "unsupported_converter"),
                self.channel(7, "private-team", p.COMMON[-1], "explicit_converter"),
                self.channel(8, "coze_chat", "none", "explicit_compatibility"),
                self.channel(9, "openai", p.OLLAMA, "explicit_converter")]
        result = p.review(self.scan, [{"channels": rows, "next_after": 0}])
        self.assertNotIn("private-team", json.dumps(result))
        self.assertEqual(5, result["review"])
        self.assertEqual(["registered", "explicit", "declare_protocol", "name_collision", "compatible_alias",
                          "invalid_converter", "explicit", "name_collision", "new_converter"],
                         [r["action"] for r in result["rows"]])

    def test_page_chain_and_schema(self):
        page = {"channels": [self.channel(i) for i in range(1,201)], "next_after": 200}
        last = {"channels": [self.channel(300)], "next_after": 0}
        self.assertEqual(201, len(p.review(self.scan, [page, last])["rows"]))
        for bad in ([], [page], [page, page, last], [last, last], [dict(page, next_after=201),last],
                    [dict(page, next_after=True),last], [page,dict(last,channels=[])],
                    [dict(last, channels=[self.channel(0)])], [dict(last, channels=[self.channel(True)])],
                    [dict(last, channels=[dict(self.channel(1), api_key="private")])],
                    [dict(last, channels=[self.channel(1, "openai", "", "explicit_converter")])],
                    [dict(page, channels=page["channels"][:-1]), last], [dict(last, extra=3)]):
            self.assertRaises(ValueError, p.review, self.scan, bad)
        with self.assertRaises(ValueError):
            p.parse(b'[{"next_after":0,"next_after":2,"channels":[]}]')
        with self.assertRaises(ValueError):
            p.review(dict(self.scan,preserved=False), [last])
