import copy
import unittest
from unittest.mock import patch

import evidence as e
import probe
import workload as w


class Evidence(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        clip = bytes(range(256))
        cls.media = w.media_manifest(clip)
        with probe.origin(clip) as server:
            cls.direct = probe.exercise(server)

    def test_mock_requires_every_direct_control(self):
        e.check_controls(self.direct, self.media)
        for key, attr, value in (("image.ok", "images", list(reversed(self.media["images"]))),
                                 ("image.empty", "http", 502), ("speech.ok", "sha", w.sha(b"")),
                                 ("video.lost", "http", 200), ("video.ok", "state", "completed")):
            bad = copy.deepcopy(self.direct)
            bad[key][0]["client"][attr] = value
            with self.subTest(key=key), self.assertRaises(ValueError):
                e.check_controls(bad, self.media)
        for mutate in (lambda d: d.pop("video.failed"),
                       lambda d: d["image.ok"][0].update(step_sha="x"),
                       lambda d: d["image.empty"][0]["origin"].clear(),
                       lambda d: d["video.ok"].reverse(),
                       lambda d: d["video.lost"][0]["origin"][0].update(accepted=False),
                       lambda d: d["video.seek"][-2]["client"].update(interval="bytes 0-99/256")):
            bad = copy.deepcopy(self.direct)
            mutate(bad)
            with self.assertRaises(ValueError):
                e.check_controls(bad, self.media)

    def routed(self, case):
        rows = copy.deepcopy(self.direct[case])
        for row in rows:
            row["gateway"] = {"attempts": [
                {k: item[k] for k in ("op", "http", "parent")} for item in row["origin"]],
                "ingress": [{"op": row["origin"][0]["op"], "request": w.sha(b"123"), "parent": ""}],
                "overloaded": False, "writes": 0, "tasks": []}
        return rows

    def judge(self, case, rows):
        return e.evaluate(case, rows, self.media, set())

    def test_exact_delivery_and_no_duplicate_dispatch(self):
        row = self.routed("image.ok")
        self.assertEqual(self.judge("image.ok", row)["result"], "met")
        row[0]["client"]["images"].reverse()
        self.assertIn("image_payload", self.judge("image.ok", row)["issues"])
        row = self.routed("speech.ok")
        row[0]["gateway"]["overloaded"] = None
        self.assertEqual(self.judge("speech.ok", row)["result"], "met")
        row[0]["origin"] *= 2
        self.assertIn("dispatch_count", self.judge("speech.ok", row)["issues"])
        row = self.routed("speech.ok")
        row[0]["gateway"]["attempts"] = []
        self.assertEqual(self.judge("speech.ok", row)["result"], "unverified")
        row[0]["gateway"]["overloaded"] = True
        self.assertEqual(self.judge("speech.ok", row)["result"], "unverified")

    @patch.object(w, "CASES", ("edit.ok",))
    def test_image_delivery_must_agree_with_native_attempt(self):
        captures = {"direct": {"edit.ok": self.direct["edit.ok"]}}
        for arm in e.ARMS:
            profile, product = arm.split(".")
            rows = self.routed("edit.ok")
            settings = dict(profile=profile, redis=True, driver="sora", max_sends=1, channel_type="sora")
            log = dict(request=rows[0]["gateway"]["ingress"][0]["request"],
                       status="success", terminal="completed", delivery="delivered")
            if product == "laiai":
                settings.update(workflow=1 if profile == "default" else 2)
            else:
                settings.update(workflow=0, monitor=True, disk_limit=95, disk_pct=93.0,
                                channel_type="openai" if profile == "default" else "sora")
                log.update(status="consume", terminal="", delivery="")
            captures[arm] = dict(settings=settings, trace={"edit.ok": rows},
                                 native=dict(logs=[log], drops=0, attempt_drops=0))
        logs = captures["configured.laiai"]["native"]["logs"]
        logs[0]["delivery"] = "canceled"
        result = e.report(captures, self.media)["matrix"]
        for arm in e.ARMS:
            expected = "difference" if arm == "configured.laiai" else "met"
            self.assertEqual(result[arm]["edit.ok"]["result"], expected)
        logs.clear()
        self.assertEqual(e.report(captures, self.media)["matrix"]["configured.laiai"]["edit.ok"]["result"],
                         "unverified")

    def test_fault_forwarded_and_error_body_are_distinct(self):
        for case in ("image.empty", "image.invalid", "speech.empty", "speech.invalid"):
            row = self.routed(case)
            self.assertIn("non_delivery_2xx", self.judge(case, row)["issues"])
            row[0]["client"], _ = probe.project(case, 502, {"content-type": w.JSON}, probe.rejection())
            self.assertEqual(self.judge(case, row)["result"], "met")
        self.assertIn("error_envelope_2xx", self.judge("speech.business", self.routed("speech.business"))["issues"])
        self.assertEqual(self.judge("image.partial", self.routed("image.partial"))["result"], "partial")

    def test_internal_failure_does_not_count_as_an_intentional_rejection(self):
        row = self.routed("speech.invalid")
        row[0]["client"], _ = probe.project("speech.invalid", 500, {"content-type": w.JSON}, probe.rejection())
        self.assertEqual(self.judge("speech.invalid", row)["result"], "difference")

    def test_non_delivery_is_not_proven_by_an_unrelated_origin_failure(self):
        row = self.routed("speech.invalid")
        row[0]["client"], _ = probe.project("speech.invalid", 502, {"content-type": w.JSON}, probe.rejection())
        row[0]["origin"][0]["sha"] = w.sha(w.WAVE)
        self.assertIn("wrong_origin_reply", self.judge("speech.invalid", row)["missing"])

    def test_rejection_requires_real_origin_or_no_dispatch_as_applicable(self):
        self.assertIn("unexpected_dispatch", self.judge("image.unauthorized", self.routed("image.unauthorized"))["issues"])
        row = self.routed("image.rejected")
        row[0]["origin"] = row[0]["gateway"]["attempts"] = []
        self.assertIn("dispatch_count", self.judge("image.rejected", row)["issues"])

    def test_compare_requires_equal_case_sets_and_blocks_blanket_rejection(self):
        rows = {case: dict(case=case, result="met") for case in w.CASES}
        rows["image.ok"].update(result="difference")
        e.require_positive_controls(rows)
        self.assertEqual(rows["image.empty"]["result"], "unverified")
        self.assertEqual(rows["speech.empty"]["result"], "met")
        self.assertEqual(rows["image.ok"]["result"], "difference")
        with self.assertRaises(ValueError):
            e.report({"direct": self.direct}, self.media)
        with self.assertRaises(ValueError):
            e.check_settings("default.laiai", {"workflow": 2})
        with self.assertRaises(ValueError):
            e.check_settings("configured.new_api", {"workflow": 1})

    def test_configured_reference_uses_its_native_sora_channel(self):
        settings = dict(profile="configured", workflow=0, driver="sora", redis=True,
                        max_sends=1, channel_type="sora", monitor=True, disk_limit=95, disk_pct=93.0)
        e.check_settings("configured.new_api", settings)
        for override in (dict(channel_type="openai"), dict(monitor=False), dict(disk_limit=0)):
            with self.assertRaises(ValueError):
                e.check_settings("configured.new_api", dict(settings, **override))
        with self.assertRaises(ValueError):
            e.check_settings("default.new_api", dict(settings, profile="default"))

    def test_media_download_requires_independent_gateway_write_and_receipt(self):
        video = self.direct["video.seek"]
        local = w.sha(b"local")
        remote = video[0]["origin"][0]["id"]
        rows = []
        controls = {x["step"]: x for x in video}
        for step in probe.steps("video.seek"):
            record = copy.deepcopy(controls.get(step, {}))
            first = step == "submit"
            task = dict(id=local, remote=remote, owner=True, driver=True, version=2,
                        events=int(not first), artifacts=int(not first), downloaded=256 if step == "file" else 0,
                        phase="bound" if first else "terminal", state="queued" if first else "completed")
            client = record.get("client")
            if first:
                client["id"] = local
            if step == "poll":
                client = None
            if step == "read_final":
                client = dict(controls["poll"]["client"], id=local)
            op = e.expected_op("video.seek", step)
            calls = record.get("origin", [])
            attempts = [{k: x[k] for k in ("op", "http", "parent")} for x in calls] if step not in w.READS else []
            ingress = [dict(op=op, request="", parent="" if first else local)] if client else []
            gw = dict(ingress=ingress, tasks=[task], overloaded=False, attempts=attempts, writes=int(step in w.READS))
            rows.append(dict(step=step, step_sha=probe.step_hash("video.seek", step),
                             client=client, origin=calls, gateway=gw))
        self.assertEqual(self.judge("video.seek", rows)["result"], "met")
        rows[0]["client"]["model_ok"] = False
        self.assertIn("submit_receipt", self.judge("video.seek", rows)["issues"])
        rows[0]["client"]["model_ok"] = True
        rows[-1]["gateway"]["ingress"][0]["parent"] = w.sha(b"another")
        self.assertIn("ingress_binding", self.judge("video.seek", rows)["missing"])
        rows[-1]["gateway"]["ingress"][0]["parent"] = local
        rows[-1]["gateway"]["writes"] = 0
        self.assertEqual(self.judge("video.seek", rows)["result"], "unverified")
        rows[-1]["gateway"]["writes"] = 1
        rows[-1]["gateway"]["tasks"][0]["downloaded"] = 0
        self.assertIn("missing_download_receipt", self.judge("video.seek", rows)["issues"])
        rows[-1]["gateway"]["tasks"][0]["downloaded"] = 256
        rows[-3]["gateway"]["tasks"][0]["downloaded"] = 256
        self.assertIn("premature_download_receipt", self.judge("video.seek", rows)["issues"])
        rows[-1]["origin"][0]["parent"] = w.sha(b"other")
        self.assertIn("file_binding", self.judge("video.seek", rows)["issues"])

    def test_loss_preserves_pending_and_does_not_certify_delivery(self):
        task_id = w.sha(b"local")
        sample = {"id": task_id, "remote": "", "state": "queued", "phase": "confirming",
                  "owner": True, "driver": True, "version": 2, "events": 0, "artifacts": 0, "downloaded": 0}
        view, _ = probe.project("video.lost", 202, {"content-type": w.JSON},
                                w.encode({"id": "local", "model": "sora-2", "phase": "confirming", "status": "queued"}))
        rows = []
        for step in probe.steps("video.lost"):
            polls = step in w.POLL
            client = None if polls else dict(view, http=200 if step == "read_final" else 202)
            submit = step == "submit"
            origin = copy.deepcopy(self.direct["video.lost"][0]["origin"]) if submit else []
            rows.append(dict(step=step, step_sha=probe.step_hash("video.lost", step), client=client, origin=origin,
                             gateway=dict(tasks=[sample], overloaded=False, writes=0,
                                          ingress=[] if polls else [dict(op="poll" if step == "read_final" else "video",
                                                                        request="", parent=task_id if step == "read_final" else "")],
                                          attempts=[dict(op="video", parent="", http=0)] if submit else [])))
        self.assertEqual(self.judge("video.lost", rows)["result"], "unconfirmed")
        rows[1]["gateway"]["tasks"] = [dict(sample, phase="bound")]
        self.assertIn("uncertain_binding", self.judge("video.lost", rows)["issues"])
        rows[1]["gateway"]["tasks"] = [sample]
        rows[0]["origin"][0]["accepted"] = False
        self.assertIn("uncertain_binding", self.judge("video.lost", rows)["issues"])
        rows[0]["origin"][0]["accepted"] = True
        rows[1]["origin"] = self.direct["video.lost"][1]["origin"]
        rows[1]["gateway"]["attempts"] = [dict(op="video", parent="", http=200)]
        self.assertIn("duplicate_create", self.judge("video.lost", rows)["issues"])
        rows[1]["origin"] = rows[1]["gateway"]["attempts"] = []
        sample["state"] = "completed"
        self.assertIn("uncertain_binding", self.judge("video.lost", rows)["issues"])


if __name__ == "__main__":
    unittest.main()
