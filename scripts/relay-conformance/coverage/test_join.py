"""Fast offline unit tests for the E05 merger."""
from pathlib import Path
import tempfile
import unittest

import join
import record


class RulesTest(unittest.TestCase):
    def test_reference_inputs_match_only_the_registered_unknowns(self):
        formats = join.module("formats")
        entries = formats.definitions()
        rows = [dict(来源=vendor, 方法="POST", 公开路径=path, 输入="待逐个解码确认", 实测输入="json",
                     未测输入="", 输入核对="参考输入待确定") for vendor, path, _ in entries]
        other = dict(来源="host", 方法="POST", 公开路径="/v1/videos", 输入="json|multipart",
                     实测输入="json", 未测输入="multipart", 输入核对="部分输入未测")
        for name, value in (("来源", "other"), ("方法", "GET"), ("公开路径", "/wrong"),
                            ("输入", "json"), ("实测输入", "multipart"), ("输入核对", "夹具输入匹配")):
            with self.subTest(field=name), self.assertRaises(ValueError):
                join.match_formats([dict(rows[0], **{name: value}), *rows[1:], other], entries)
        for invalid in (rows[1:], rows + [rows[-1]], [*rows, dict(rows[0], 来源="unknown")]):
            with self.assertRaises(ValueError):
                join.match_formats(invalid, entries)
        join.match_formats([*rows, other], entries)
        self.assertEqual({r["输入核对"] for r in rows}, {"参考解码器与夹具匹配"})
        self.assertEqual(join.input_gaps([*rows, other])[0], [other])
        self.assertEqual(len(rows), 62)

    def test_duplicate_fields_and_non_json_numbers(self):
        for raw in ('{"x":1, "x":2}', '{"x":{"a":true, "a":true}}', '{"x":NaN}'):
            with self.subTest(raw=raw), self.assertRaises(ValueError):
                join.decode(raw)

    def test_identity_includes_source_and_method(self):
        rows = [{"来源": s, "方法": m, "公开路径": "/a"}
                for s, m in [("one", "GET"), ("two", "GET"), ("one", "HEAD")]]
        self.assertEqual(len(join.by_key(rows)), 3)
        with self.assertRaises(ValueError):
            join.by_key([*rows, dict(rows[0], 依据="other")])

    def test_each_variant_needs_both_transports_and_all_four_cases(self):
        key = ("host", "POST", "/:mode/mj/submit/imagine")
        paths = [f"/{mode}/mj/submit/imagine" for mode in ("fast", "relax", "turbo")]
        rows = [(path, plane, case) for path in paths for plane in ("gin", "caddy")
                for case in ("success", "unauthorized", "unsupported", "upstream_failure")]
        join.check_grid(key, paths, rows)
        for invalid in (rows[:-1], rows[1:] + [rows[-1]], rows + [rows[0]], rows[:-1] + [(paths[0], "gin", "setup")]):
            with self.assertRaises(ValueError):
                join.check_grid(key, paths, invalid)

    def test_wrong_package_or_order(self):
        def event(action, name=None):
            item = dict(Package=join.PACKAGE, Action=action)
            if name:
                item["Test"] = name
            return item
        good = [event("run", "T"), event("pass", "T"), event("pass")]
        join.check_events("creative", good)
        for events in (good[:-1], good[::-1], good + [good[-1]],
                       [dict(good[0], Package="other"), *good[1:]],
                       [good[0], event("skip", "T"), good[-1]],
                       [good[0], event("run", "T/a"), *good[1:]],
                       [good[0], dict(event("output", "T"), Output="noise"), *good[1:]]):
            with self.assertRaises(ValueError):
                join.check_events("creative", events)

    def test_report_retains_only_measurements_and_status(self):
        events = [dict(Action="run", Test="x", Package="pkg"),
                  dict(Action="output", Output="unrelated log"),
                  dict(Action="output", Test="x", Package="pkg", Output='trace ALIBABA {"case":"success"}'),
                  dict(Action="pass", Package="pkg")]
        self.assertEqual(record.retain(events, " ALIBABA "), [
            events[0], dict(Action="output", Test="x", Package="pkg", Output=' ALIBABA {"case": "success"}'),
            events[-1]])

    def test_bad_input_never_publishes_report(self):
        with tempfile.TemporaryDirectory() as d:
            out = Path(d) / "report"
            with self.assertRaises((ValueError, OSError)):
                join.run(Path(d), out, "f" * 40, False)
            self.assertFalse(out.exists())

    def test_no_empty_or_duplicate_variants(self):
        for values in ([], [""], ["x", "x"]):
            cells = [(v, plane, case) for v in values for plane in join.PLANES for case in join.CASES]
            with self.subTest(values=values), self.assertRaises(ValueError):
                join.check_grid("test", values, cells)

    def test_unknown_status_field(self):
        events = [dict(Package=join.PACKAGE, Action="run", Test="T", Output="extra"),
                  dict(Package=join.PACKAGE, Action="pass", Test="T"),
                  dict(Package=join.PACKAGE, Action="pass")]
        with self.assertRaises(ValueError):
            join.check_events("creative", events)

    def test_local_identity_and_gate(self):
        example = dict(Method="POST", Path="/x", Gate="vendor")
        for rows in [[example, dict(example, Gate="")], [dict(example, Gate="other")]]:
            with self.subTest(rows=rows), self.assertRaises(ValueError):
                join.check_local(dict(routes=rows, providers=["local"], families=["vendor"]))


if __name__ == "__main__":
    unittest.main()
