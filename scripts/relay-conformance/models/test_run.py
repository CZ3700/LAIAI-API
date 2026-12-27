import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

import run


class Models(unittest.TestCase):
    def setUp(self):
        self.cases = [("google", "veo-3.0-generate-001"), ("vertex-ai", "veo-3.0-generate-001"),
                      ("vertex-ai", "gemini-omni-1.2-flash"), ("sunoapi", "suno_music")]
        self.binding = {"reference": run.PIN, "candidate": "d" * 40, "inventory": run.SHA, "go": "go1.26.10"}
        self.events = []
        self.event("run", run.TEST)
        self.event("output", run.TEST, "BINDING", self.binding)
        for plugin, model in self.cases:
            row = run.expected(plugin, model)
            if row:
                test = f"{run.TEST}/{plugin}/{model}"
                self.event("run", test)
                self.event("output", test, "MODEL", row)
                self.event("pass", test)
        self.event("pass", run.TEST)
        self.event("pass", "")

    def event(self, action, name, tag="", data=None):
        event = dict(Action=action, Package=run.PACKAGE, Test=name)
        if data is not None:
            event["Output"] = f"test.go:10: {tag} {json.dumps(data)}\n"
        self.events.append(event)

    def check(self, events):
        return run.report(self.cases, self.binding, events)

    def test_declarations_not_unique_model_names(self):
        rows = self.check(self.events)
        self.assertEqual(len(rows), 4)
        self.assertEqual(rows[0]["provider"], "veo")
        self.assertEqual(rows[1]["provider"], "vertex")
        self.assertEqual(rows[2]["ingress"], "/v1/videos")
        self.assertEqual(rows[2]["upstream"], "/v1beta1/projects/lab-vertex/locations/global/interactions")
        self.assertEqual(rows[2]["selector"], "model")
        self.assertEqual(rows[2]["status"], "合成回放通过")
        self.assertEqual(rows[2]["polls"], 1)
        self.assertEqual(rows[3]["selector"], "action")
        self.assertEqual(rows[3]["value"], "MUSIC")
        self.assertTrue(all(r["live"] == "未测" for r in rows))

    def test_omni_must_not_claim_veo(self):
        for model in run.OMNI:
            observed = run.expected("vertex-ai", model)
            self.assertEqual(observed["value"], model)
            self.assertTrue(observed["upstream"].endswith("/global/interactions"))
        for event in self.events:
            if event["Action"] == "output" and "gemini-omni" in event["Test"]:
                event["Output"] = event["Output"].replace("/global/interactions", "/global/fetchPredictOperation")
        with self.assertRaises(ValueError):
            self.check(self.events)

    def test_completeness_and_order(self):
        for i, e in enumerate(self.events):
            with self.subTest(drop=i), self.assertRaises(ValueError):
                self.check(self.events[:i] + self.events[i+1:])
            with self.subTest(duplicate=i), self.assertRaises(ValueError):
                self.check(self.events[:i] + [e] + self.events[i:])
        for i in range(1, len(self.events)):
            with self.subTest(order=i), self.assertRaises(ValueError):
                self.check(self.events[:i-1] + self.events[i-1:i+1][::-1] + self.events[i+1:])

    def test_non_objects_and_trailing_null(self):
        for events in ([None] + self.events[1:], self.events + [None]):
            with self.assertRaises(ValueError):
                self.check(events)

    def test_wrong_scope_and_evidence(self):
        for i, field, value in [(3, "Package", "other"), (4, "Action", "skip"), (6, "Test", self.events[3]["Test"])]:
            events = list(self.events)
            events[i] = {**events[i], field: value}
            with self.assertRaises(ValueError):
                self.check(events)
        for i in (1, 3):
            prefix, data = self.events[i]["Output"].split("{", 1)
            row = json.loads("{" + data)
            for key in row:
                for bad in (True, None, "wrong"):
                    changed = {**row, key: bad}
                    events = list(self.events)
                    events[i] = {**events[i], "Output": prefix + json.dumps(changed)}
                    with self.subTest(field=key), self.assertRaises(ValueError):
                        self.check(events)

    def test_changed_inventory_with_self_consistent_manifest(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            data = b"model\n" * 121
            (folder / "models.tsv").write_bytes(data)
            manifest = {"reference": run.PIN, "candidate": "f"*40, "dirty": False,
                        "files": {"models.tsv": run.sha(data)}}
            (folder / "manifest.json").write_text(json.dumps(manifest))
            with self.assertRaises(ValueError):
                run.inventory(folder)

    def test_duplicate_json_members_cannot_replace_the_observation(self):
        events = list(self.events)
        events[3] = {**events[3], "Output": events[3]["Output"].replace("{", '{"submits":0,', 1)}
        with self.assertRaises(ValueError):
            self.check(events)

    def test_attempt_and_delivery(self):
        self.assertEqual(self.check(self.events)[0]["delivery"], "available")
        image = run.expected("alibaba", "qwen-image")
        self.assertEqual((image["delivery"], image["attempts"], image["polls"]), ("delivered", 1, 0))
        self.assertEqual(run.expected("alibaba", "wan2.5-i2i-preview")["delivery"], "available")
        self.assertEqual(run.expected("vidu", "viduq2-pro-fast")["upstream"], "/ent/v2/start-end2video")

    def test_verify_rejects_modified_outputs_and_different_commits(self):
        raw = b"".join(json.dumps(event).encode() + b"\n" for event in self.events)
        files = run.evidence(self.cases, "a"*40, self.binding, raw)
        with tempfile.TemporaryDirectory() as tmp, \
                mock.patch.object(run, "inventory", return_value=("a"*40, self.cases)), \
                mock.patch.object(run, "revision", return_value=self.binding["candidate"]) as revision:
            out = Path(tmp)
            for name, data in files.items():
                (out / name).write_bytes(data)
            with mock.patch("builtins.print"):
                run.run(None, out, verify=True)
            for name, data in files.items():
                (out / name).write_bytes(data.replace(b"google", b"notgoogle", 1))
                with self.subTest(name=name), self.assertRaises(ValueError):
                    run.run(None, out, verify=True)
                (out / name).write_bytes(data)
            revision.return_value = "c"*40
            with self.assertRaises(ValueError):
                run.run(None, out, verify=True)

    def test_race_build_keeps_sdk_but_not_service_environment(self):
        with mock.patch.dict(os.environ, {"LAIAI_PG_TEST_DSN": "postgres://127.0.0.1/test",
                                          "SDKROOT": "/test/sdk", "HTTP_PROXY": "unused",
                                          "API_KEY": "unused"}, clear=True):
            env = run.local_env()
            self.assertEqual(env["SDKROOT"], "/test/sdk")
            self.assertNotIn("HTTP_PROXY", env)
            self.assertNotIn("API_KEY", env)

    def test_local_only(self):
        for bad in ("", "postgres://remote/x", "postgres://localhost/x?hostaddr=127.0.0.1",
                    "postgres://localhost/x?options=foo", "postgres://localhost/x?host=/tmp&host=/tmp",
                    "postgres://localhost/x?search_path=public", "postgres://localhost/x?service=x"):
            with mock.patch.dict(os.environ, {"LAIAI_PG_TEST_DSN": bad}), self.assertRaises(ValueError):
                run.local_env()


if __name__ == "__main__":
    unittest.main()
