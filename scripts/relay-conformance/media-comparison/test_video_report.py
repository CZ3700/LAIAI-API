"""The reported result must change when evidence changes, including failed delivery."""

from copy import deepcopy
from unittest import TestCase

import probe
import video_capture as vc
import video_report as report
import workload as w


def example():
    clip = b"bytes" * 80
    media = w.media_manifest(clip)
    with vc.origin("kling", clip) as service:
        direct = vc.direct(service)
    job = vc.job_id("kling", "json")
    uid = probe.task_hash("public")
    row = dict(
        id=uid,
        remote=probe.task_hash("text2video:" + job),
        phase="bound",
        state="queued",
        driver=True,
        owner=True,
        version=2,
        events=0,
        artifacts=0,
        downloaded=0,
    )
    data = []
    for step in vc.steps("json"):
        view = None
        gw = dict(ingress=[], attempts=[], tasks=[], writes=0, overloaded=None)
        origin = []
        if step == "submit":
            origin = direct["json"][:1]
        elif step == "poll":
            origin = direct["json"][1:-1]
            row.update(state="completed", phase="terminal", events=1, artifacts=1)
        elif step in ("head", "file"):
            origin = deepcopy(direct["json"][-1:])
            if step == "head":
                origin[0]["method"] = "HEAD"
            else:
                row["downloaded"] = len(clip)
        if step != "poll":
            req = vc.request("kling", "json", step)
            op, _ = probe.operation(req.method, req.path.format(id="public"))
            gw["ingress"].append(
                dict(op=op, parent="" if step == "submit" else uid, request=w.sha(step.encode()))
            )
            body = w.encode(dict(status=row["state"], model="kling-v2-6", id="public"))
            headers, code = {"content-type": w.JSON}, 200
            if step.startswith(("anon_", "denied_")):
                body, code = vc.REJECT, 404 if step.startswith("denied") else 401
            elif step in ("file", "head"):
                headers = {"content-type": "video/mp4", "content-length": str(len(clip))}
                body = clip if step == "file" else b""
            view, _ = probe.project("video.ok", code, headers, body, "kling-v2-6")
            view.update(redirect=False, exposed=False, pending=False)
        gw["tasks"] = [deepcopy(row)]
        gw["attempts"] = [dict(http=o["http"], op="other", parent="") for o in origin]
        data.append(
            dict(
                client=view,
                origin=origin,
                gateway=gw,
                step=step,
                step_sha=vc.step_hash("kling", "json", step),
            )
        )
    return data, direct, media


class Judgment(TestCase):
    @classmethod
    def setUpClass(cls):
        cls.data, cls.direct, cls.media = example()

    def evaluate(self, rows):
        return report.judge("kling", "laiai", "json", rows, self.direct, self.media, set())

    def test_independent_delivery(self):
        self.assertEqual(self.evaluate(self.data)["result"], "met")
        damaged = deepcopy(self.data)
        damaged[-1]["gateway"].update(attempts=[], writes=1)
        self.assertEqual(self.evaluate(damaged)["result"], "met")

    def test_stored_job_requires_the_declared_prefix(self):
        for prefix in ("", "other:", "image2video:"):
            rows = deepcopy(self.data)
            for row in rows:
                row["gateway"]["tasks"][0]["remote"] = probe.task_hash(prefix + vc.job_id("kling", "json"))
            self.assertIn("persistent_binding", self.evaluate(rows)["issues"])
        job = vc.job_id("jimeng", "multipart")
        wire_id = probe.task_hash(job)
        self.assertEqual(
            report.binding("jimeng", "laiai", "multipart", wire_id),
            probe.task_hash("jimeng_vgfm_t2v_l20:" + job),
        )
        self.assertEqual(report.binding("jimeng", "new_api", "multipart", wire_id), wire_id)
        with self.assertRaises(ValueError):
            report.binding("jimeng", "laiai", "multipart", w.sha(b"wrong"))

    def test_expired_file_refresh_is_bounded_and_correlated(self):
        for name in ("kling", "hailuo"):
            with vc.origin(name, b"bytes" * 80) as origin:
                direct = vc.direct(origin)
            sequence = direct["expired"]
            first = sequence[-1:]
            refresh = sequence[1:-1]
            full = first + refresh + first
            attempts = [dict(http=e["http"]) for e in refresh]

            def verify(calls, writes, visible):
                sample = dict(
                    client=None,
                    origin=calls,
                    gateway=dict(overloaded=False, attempts=visible, writes=writes),
                )
                issues, missing = set(), set()
                expected = report.expected_calls("expired", "file", direct, len(calls))
                report.trace("file", sample, "", expected, issues, missing)
                return issues | missing

            self.assertFalse(verify(first, 1, []))
            self.assertFalse(verify(full, len(full), attempts))
            if name == "hailuo":
                # The original terminal poll saved a stable file_id. A gateway
                # may use that reference without a fresh generation query.
                direct_file = first + refresh[-1:] + first
                self.assertFalse(verify(direct_file, 3, attempts[-1:]))
                self.assertTrue(verify(first + refresh[:1] + first, 3, attempts[:1]))
                broken = deepcopy(direct_file)
                broken[1]["matches"] = False
                self.assertTrue(verify(broken, 3, attempts[-1:]))
            self.assertTrue(verify(full, len(full) - 1, attempts))
            self.assertTrue(verify(full, len(full), []))
            altered = deepcopy(full)
            altered[1]["job"] = w.sha(b"stale")
            for calls in (
                [],
                altered,
                first * 2,
                full[1:],
                full[:-1],
                full + refresh + first,
                first + sequence,
                first + refresh[::-1] + first if name == "hailuo" else full * 2,
            ):
                self.assertTrue(verify(calls, len(calls), attempts))

    def test_confirmation_is_explicit(self):
        body = w.encode(dict(reason_code="acceptance_unknown"))
        self.assertTrue(vc.pending_receipt({"retry-after": "5"}, body))
        self.assertFalse(vc.pending_receipt({}, body))
        for bad in (b"{}", b"[]", b"bad", w.encode(dict(reason_code="scheduled"))):
            self.assertFalse(vc.pending_receipt({"retry-after": "5"}, bad))

    def test_no_credit_for_incomplete_workflows(self):
        for key, path, value in [
            ("status", ("read", "client", "state"), "failed"),
            ("wrong_model", ("read", "client", "model_ok"), False),
            ("redirect", ("file", "client", "redirect"), True),
            ("wrong_bytes", ("file", "client", "sha"), w.sha(b"bad")),
            ("no_owner", ("file", "gateway", "tasks", 0, "owner"), False),
            ("wrong_job", ("read", "gateway", "tasks", 0, "remote"), w.sha(b"wrong")),
            ("late_settlement", ("file", "gateway", "tasks", 0, "events"), 2),
            ("receipt", ("submit", "client", "id"), w.sha(b"different")),
            ("alias", ("submit", "gateway", "tasks", 0, "driver"), False),
            ("extra_effect", ("submit", "origin"), self.direct["json"][:1] * 2),
            ("no_poll", ("poll", "origin"), []),
            ("leak", ("read", "client", "exposed"), True),
            ("file_peer", ("denied_file", "client", "http"), 200),
            ("no_digest_ack", ("file", "gateway", "tasks", 0, "downloaded"), 0),
            ("before_download", ("head", "gateway", "tasks", 0, "downloaded"), 400),
            ("overload", ("submit", "gateway", "overloaded"), True),
            ("anonymous_file", ("anon_file", "origin"), self.direct["json"][-1:]),
            ("job_reads_swapped", ("read", "gateway", "ingress", 0, "parent"), w.sha(b"other")),
            ("writes", ("file", "gateway", "attempts"), []),
        ]:
            with self.subTest(key=key):
                trial = deepcopy(self.data)
                item = next(row for row in trial if row["step"] == path[0])
                for field in path[1:-1]:
                    item = item[field]
                item[path[-1]] = value
                self.assertNotEqual(self.evaluate(trial)["result"], "met")

    def test_rejects_changed_or_missing_record(self):
        for damaged in (self.data[:-1], self.data * 2, self.data[::-1]):
            with self.assertRaises(ValueError):
                self.evaluate(damaged)
        for key, value in (("step_sha", "replaced"), ("client", None), ("extra", "unsafe")):
            damaged = deepcopy(self.data)
            damaged[0][key] = value
            with self.assertRaises(ValueError):
                self.evaluate(damaged)

    def test_profile_control(self):
        settings = dict(
            disk_limit=95,
            disk_pct=80,
            monitor=True,
            driver="kling",
            channel_type="kling",
            workflow=0,
            max_sends=4,
            code=50,
            profile="video_kling",
            model="kling-v2-6",
            redis=True,
        )
        report.check_settings("kling", "new_api", settings)
        for key, value in [
            ("monitor", False),
            ("code", 55),
            ("disk_limit", 99),
            ("model", "sora-2"),
            ("profile", "video_sora"),
            ("max_sends", 0),
            ("redis", False),
        ]:
            with self.assertRaises(ValueError):
                report.check_settings("kling", "new_api", {**settings, key: value})
