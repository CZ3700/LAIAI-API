import unittest

import probe
import workload as w


class Probes(unittest.TestCase):
    def test_registered_sequence_has_no_unconditional_cancel(self):
        self.assertEqual(probe.steps("video.ok"), [
            "submit", "read_queued", "poll_running", "read_running", "poll", "read_final",
            "denied_status", "denied_file", "file"])
        self.assertEqual(probe.steps("video.seek")[-3:], ["head", "range", "file"])
        self.assertEqual(probe.steps("video.idempotent")[:3], ["submit", "repeat", "conflict"])
        self.assertEqual(probe.steps("video.remix", direct=True),
                         ["submit", "poll", "remix", "poll_remix", "file"])
        self.assertEqual(probe.steps("video.lost"), ["submit", "repeat", "poll", "read_final"])
        self.assertEqual(probe.steps("video.unauthorized"), ["submit"])
        self.assertEqual(probe.steps("image.partial"), ["submit"])

    def test_sensitive_text_never_reaches_projection(self):
        raw = w.encode({"id": "test_id_2", "status": "completed", "model": "sora-2",
                        "error": {"message": "private"}, "url": "https://example.invalid/private"})
        observation, identity = probe.project("video.ok", 200, {"content-type": w.JSON}, raw)
        self.assertEqual(identity, "test_id_2")
        self.assertEqual(observation["id"], w.sha(identity.encode()))
        self.assertEqual(observation["state"], "completed")
        self.assertTrue(observation["error"])
        self.assertNotIn("private", str(observation))
        self.assertNotIn(identity, str(observation))
        for value in ("https://example.invalid", "../wrong", "a/../../b", "a?b"):
            _, identity = probe.project("video.ok", 200, {}, w.encode({"id": value}))
            self.assertFalse(identity)

    def test_direct_controls_real_http(self):
        # Transport only. Full runner requires ffmpeg to generate and decode a real MP4.
        clip = bytes(range(256))
        with probe.origin(clip) as server:
            data = probe.exercise(server)
        self.assertEqual(list(data), list(w.CASES))
        self.assertEqual(data["video.lost"][0]["client"]["http"], 0)
        self.assertTrue(data["video.lost"][0]["origin"][0]["accepted"])
        self.assertEqual(data["video.lost"][1]["client"]["http"], 200)
        self.assertEqual(data["video.ok"][-1]["client"]["sha"], w.sha(clip))
        self.assertEqual(data["video.seek"][-2]["client"]["sha"], w.sha(clip[100:200]))
        self.assertEqual(data["video.seek"][-2]["client"]["interval"], "bytes 100-199/256")
        self.assertEqual(data["image.ok"][0]["client"]["images"], list(map(w.sha, w.IMAGES)))
        self.assertEqual(data["image.invalid"][0]["client"]["images"], ["invalid"])
        self.assertEqual(data["speech.ok"][0]["client"]["sha"], w.sha(w.WAVE))
        self.assertEqual(data["speech.unauthorized"][0]["client"]["http"], 401)
        self.assertEqual(data["speech.unsupported"][0]["client"]["http"], 404)
        self.assertTrue(data["transcribe.ok"][0]["client"]["text_ok"])
        self.assertNotIn(w.UPSTREAM, str(data))
        self.assertNotIn(w.TEXT, str(data))
        self.assertNotIn("静默样本", str(data))
        for case, rows in data.items():
            for row in rows:
                with self.subTest(case=case, step=row["step"]):
                    self.assertEqual(len(row["origin"]), 1)
                    self.assertEqual(row["origin"][0]["mismatch"], [])
                    self.assertIsNone(row["gateway"])
                    self.assertEqual(row["step_sha"], probe.step_hash(case, row["step"]))


if __name__ == "__main__":
    unittest.main()
