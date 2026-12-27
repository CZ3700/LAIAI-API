"""Independent controls for the configured plugin video lifecycle comparison."""

import json
from copy import deepcopy
from pathlib import Path
from unittest import TestCase

import run
import video_capture as vc
import video_wire as v
import workload as w


class BindingTests(TestCase):
    def test_profile_allowlist(self):
        self.assertEqual([p.code for p in v.PROFILES.values()], [17, 35, 48, 50, 51, 52, 54, 55])
        self.assertEqual(
            set(v.PROFILES), {"alibaba", "hailuo", "xai", "kling", "jimeng", "vidu", "doubao", "sora"}
        )
        for name, profile in v.PROFILES.items():
            env = run.gateway_env(Path("/tmp"), "http://127.0.0.1:55550", "video_" + name, 4)
            self.assertEqual(json.loads(env["G2_VIDEO_BINDING"]), profile.binding())
        for invalid in ("", "video_", "video_sora/../", "video_OpenAI", "video_55", "video_sora\n"):
            with self.assertRaises(ValueError):
                run.gateway_env(Path("/tmp"), "http://127.0.0.1:55550", invalid, 4)
        self.assertNotIn(
            "G2_VIDEO_BINDING", run.gateway_env(Path("/tmp"), "http://127.0.0.1:55550", "default", 4)
        )

    def test_fixed_model_is_present_in_host_contract(self):
        manifest = run.HERE.parent / "plugin-hosts" / "host-protocols.tsv"
        rows = manifest.read_text().splitlines()
        for name in v.PROFILES:
            self.assertEqual(
                sum(
                    x.startswith(name + "\topenai_video\tcreate\tPOST\t/v1/videos\tjson|multipart\t")
                    for x in rows
                ),
                1,
            )

    def test_submit_semantics(self):
        for name, profile in v.PROFILES.items():
            body = v.canonical_submit(name)
            self.assertTrue(v.accepts(name, w.JSON, w.encode(body)), name)
            self.assertFalse(v.accepts(name, w.JSON, b'{"prompt":"a","prompt":"b"}'))
            self.assertFalse(v.accepts(name, w.JSON, b"[]"))
            self.assertFalse(v.accepts(name, w.JSON, w.encode(dict(body, input="secret"))))
            self.assertFalse(v.accepts(name, w.JSON, w.encode(dict(body, messages=["secret"]))))
            for key in body:
                bad = dict(body, **{key: "other"})
                self.assertFalse(v.accepts(name, w.JSON, w.encode(bad)), (name, key))
            form, payload = w.form({"model": profile.model, "prompt": v.PROMPT}, [])
            self.assertEqual(v.accepts(name, form, payload), name == "sora")
            self.assertFalse(v.accepts(name, *w.form({"prompt": v.PROMPT}, [])))

    def test_wire_roles_and_poll_targets(self):
        for name, profile in v.PROFILES.items():
            job = "job0001"
            exchanges = v.exchanges(name, job, "http://127.0.0.1:1234")
            self.assertEqual(
                [e.role for e in exchanges],
                ["submit", "poll"] + (["resolve"] if name == "hailuo" else []) + ["file"],
            )
            for e in exchanges:
                self.assertTrue(e.path.startswith("/"))
                self.assertNotIn("@id", e.path)
                if e.role != "file" or name == "sora":
                    self.assertEqual(e.auth, ("Token " if name == "vidu" else "Bearer ") + w.UPSTREAM)
                else:
                    self.assertEqual(e.auth, "")
            first, poll = exchanges[:2]
            self.assertEqual([first.path, first.method], [profile.create, "POST"])
            self.assertIn(job, str(w.parse(first.reply)))
            self.assertIn(job, str(w.parse(poll.reply)))
            self.assertEqual(poll.method, "POST" if name == "jimeng" else "GET")
            if name == "jimeng":
                self.assertEqual(w.parse(poll.body), {"task_id": job, "req_key": profile.model})
            else:
                self.assertIn(job, poll.path)
            self.assertIn(job, exchanges[-1].path)


class Controls(TestCase):
    clip = b"synthetic bytes for transport controls" * 10

    def test_direct_control_roundtrip(self):
        for name in v.PROFILES:
            with vc.origin(name, self.clip) as server:
                rows = vc.direct(server)
            vc.check_direct(name, rows, w.media_manifest(self.clip))
            self.assertEqual(set(rows), {"json", "multipart", "rejected", "failed", "expired", "lost"})
            self.assertEqual(rows["lost"][0]["http"], 0)
            self.assertEqual(rows["expired"][-1]["http"], 410)
            self.assertEqual(rows["failed"][-1]["role"], "poll")
            self.assertNotIn(w.UPSTREAM, str(rows))

    def test_tampered_controls(self):
        with vc.origin("hailuo", self.clip) as server:
            rows = vc.direct(server)
        for field, value in [
            ("role", "file"),
            ("matches", False),
            ("http", 201),
            ("job", "wrong"),
            ("accepted", False),
            ("reply", "duplicate"),
            ("size", 0),
        ]:
            damaged = deepcopy(rows)
            damaged["json"][0][field] = value
            with self.subTest(field=field), self.assertRaises(ValueError):
                vc.check_direct("hailuo", damaged, w.media_manifest(self.clip))
        with self.assertRaises(ValueError):
            vc.check_direct(
                "hailuo", {k: r for k, r in rows.items() if k != "lost"}, w.media_manifest(self.clip)
            )
        with self.assertRaises(ValueError):
            vc.check_direct("kling", rows, w.media_manifest(self.clip))

    def test_changing_a_request_breaks_its_digest(self):
        for step in ("submit", "denied_read", "denied_file", "anon_read", "anon_file", "head", "file", "read"):
            digest = vc.step_hash("sora", "json", step)
            self.assertNotEqual(digest, vc.step_hash("sora", "multipart", step))
            self.assertNotEqual(digest, vc.step_hash("kling", "json", step))
        self.assertNotEqual(
            vc.step_hash("sora", "json", "anon_read"), vc.step_hash("sora", "json", "denied_read")
        )
        self.assertNotEqual(vc.step_hash("sora", "json", "read"), vc.step_hash("sora", "json", "denied_read"))
        self.assertEqual(len(vc.CASES), 8)
        self.assertEqual(vc.steps("lost"), ["submit"])

    def test_upstream_refuses_mixed_authority(self):
        with vc.origin("kling", self.clip) as server:
            with server.capture("json", "submit") as calls:
                v0 = v.exchanges("kling", "job", server.url)[0]
                code, _, _ = vc.exchange(server.url, "POST", v0.path, v0.body, w.JSON, "Bearer wrong")
                self.assertEqual(code, 401)
                self.assertFalse(calls[0]["matches"])
                self.assertFalse(calls[0]["accepted"])
                self.assertNotIn("wrong", str(calls))
            with server.capture("json", "file") as calls:
                path = v.exchanges("kling", vc.job_id("kling", "json"), server.url)[-1].path
                code, _, _ = vc.exchange(server.url, "GET", path, b"", "", v0.auth)
                self.assertNotEqual(code, 200)
                self.assertFalse(calls[0]["matches"])
            with server.capture("json", "poll") as calls:
                old = v.exchanges("kling", "job-from-another-case", server.url)[1]
                code, _, _ = vc.exchange(server.url, "GET", old.path, b"", "", old.auth)
                self.assertEqual(code, 404)
                self.assertFalse(calls[0]["matches"])
