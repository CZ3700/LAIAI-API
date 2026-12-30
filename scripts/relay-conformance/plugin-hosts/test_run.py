"""Controls for the independent G2 plugin-host reader."""
import unittest

import run


class ContractTest(unittest.TestCase):
    def test_inventory_has_exact_methods_modes_and_encodings(self):
        rows = run.inventory()
        self.assertEqual(len(rows), 66)
        self.assertEqual(len(run.expand(rows)), 100)
        self.assertEqual(len({v["id"] for v in run.expand(rows)}), 100)
        for change in (rows[:-1], rows + [rows[0]], rows[:-1] + [rows[0]]):
            with self.assertRaises(ValueError):
                run.expand(change)

    def test_long_go_test_event_must_remain_with_same_owner(self):
        first = dict(Action="output", Package=run.PACKAGE, Test="x", Output=run.MARKER + '{"key":')
        end = {**first, "Output": '3}\n'}
        self.assertEqual(run.observations([first, end])[0]["Output"], run.MARKER + '{"key":3}\n')
        for bad in ([], [dict(end, Test="y")], [dict(end, Action="pass")], [dict(end, Output=run.MARKER)]):
            with self.assertRaises(ValueError):
                run.observations([first] + bad)

    def test_partial_replay_cannot_pass(self):
        for events in ([], [{"Action": "pass"}], [{"Action": "skip"}]):
            with self.assertRaises(ValueError):
                run.read_events(events, run.expand(run.inventory()))

    def test_submit_digest_covers_provider_defaults(self):
        v = dict(plugin="doubao", protocol="openai_image", variant="json", id="doubao")
        ref = dict(model="doubao-seedream-4-5-251128", prompt="a sunset")
        valid = run.workload.sha(run.workload.encode({**ref, "size": "2k"}))
        self.assertIn("size", run.wire_difference(v, valid, ref))
        for invalid in ("a" * 64, "multipart", run.workload.sha(run.workload.encode(ref))):
            with self.assertRaises(ValueError):
                run.wire_difference(v, invalid, ref)

    def test_duplicate_and_nonfinite_data_are_invalid(self):
        for data in ('{"http": 200, "http": 400}', '{"captured": NaN}'):
            with self.assertRaises(ValueError):
                run.decode(data)

    def test_uploads_and_json_have_explicit_image_semantics(self):
        upload = dict(__fileRef="upload", encoding="dataUrl", maxBytes=4096, mimeType="image/png")
        data = "data:image/png;base64," + run.PNG
        ref = run.materialize({"image": [upload]})
        self.assertEqual(ref, {"image": [data]})
        for change in (dict(__fileRef="unknown"), dict(maxBytes=1), dict(mimeType="image/jpeg"),
                       dict(encoding="raw"), dict(additional=True)):
            with self.assertRaises(ValueError):
                run.materialize({"image": [{**upload, **change}]})
        v = dict(plugin="doubao", protocol="openai_image", operation="edit", model="fixture")
        self.assertIn("单图", run.describe_difference(v, ref, {"image": data}))
        for bad in ({"image": []}, {"image": [data, data]}, {"image": "wrong-image"}):
            with self.assertRaises(ValueError):
                run.describe_difference(v, ref, bad)

    def test_configured_profile_isolated_by_plugin_and_operation(self):
        v = run.expand(run.inventory())
        config = run.configured.bindings(v)
        self.assertEqual(len(config), 11)
        self.assertEqual(config["sunoapi"][0]["operations"], ["responses"])
        self.assertEqual(config["google"][0]["model"], config["vertex-ai"][0]["model"])
        self.assertNotEqual(config["google"][0]["vendor"], config["vertex-ai"][0]["vendor"])
        self.assertEqual(config["doubao"][0]["operations"], ["image_edit", "image_generate"])
        self.assertEqual(config["doubao"][1]["operations"], ["responses", "video"])

    def test_render_field_differences_are_separate_from_delivery(self):
        self.assertEqual(run.configured.field_diff(["text", "type"], ["type", "text"]), "")
        self.assertIn("logprobs", run.configured.field_diff(["text", "logprobs"], ["text"]))
        self.assertIn("id", run.configured.field_diff(["text"], ["text", "id"]))
        with self.assertRaises(ValueError):
            run.configured.field_diff(["text"], ["text", "text"])

    def test_multiple_artifacts_bind_bytes_to_each_ordinal(self):
        primary = b"primary"
        hashes = [run.workload.sha(primary), run.workload.sha(run.configured.second_clip(primary))]
        run.configured.check_media("vidu", hashes, hashes)
        for bad in (hashes[:1], hashes[::-1], [hashes[0]] * 2, hashes + [hashes[-1]]):
            with self.assertRaises(ValueError):
                run.configured.check_media("vidu", bad, hashes)

    def test_split_deltas_keep_lifecycle_and_terminal_event(self):
        one = run.configured.SSE
        self.assertTrue(run.configured.valid_stream(one))
        self.assertTrue(run.configured.valid_stream(one[:5] + one[4:]))
        for bad in (one[:-1], one[1:], one[:4] + one[5:], one[:5] + one[5:6] + one[5:]):
            self.assertFalse(run.configured.valid_stream(bad))

    def test_optional_defaults_still_have_typed_meaning(self):
        base = dict(plugin="google", protocol="openai_video", model="fixture")
        left = {"parameters": {"numberOfVideos": 1}}
        for bad in (True, 0, 2, "720p"):
            with self.assertRaises(ValueError):
                run.describe_difference(base, left, {"parameters": {"sampleCount": bad}})

    def test_hosted_image_is_anonymous_download_then_inline_png(self):
        raw = run.configured.IMAGE_BYTES
        digest = run.workload.sha(raw)
        fetch = dict(headers=["Accept-Encoding", "User-Agent"], bytes=len(raw), sha=digest)
        reply = dict(artifacts=1, output="image_b64_json", root_fields=["created", "data"],
                     item_fields=["b64_json"])
        row = dict(result="image", sha=digest, reply=reply, image_fetch=fetch)
        ref = dict(output="image_url", render=dict(created=1, data=[{"url": "http://127.0.0.1/frame.png"}]))
        check = run.configured.check_image
        self.assertIn("b64_json", check(row, ref, "generate")[2])
        with self.assertRaises(ValueError):
            check(row, ref, "edit")  # upload bytes cannot be the provider's edit
        for changed in (dict(output="image_url"), dict(artifacts=2), dict(item_fields=["url"]),
                        dict(item_fields=["b64_json", "url"]), dict(root_fields=["created", "data", "url"])):
            with self.subTest(change=changed), self.assertRaises(ValueError):
                check({**row, "reply": {**reply, **changed}}, ref, "generate")
        for changed in (dict(headers=["Authorization"]), dict(headers=["Cookie"]), dict(bytes=True),
                        dict(headers=["User-Agent", "User-Agent"]), dict(bytes=0), dict(sha="a"*64)):
            with self.subTest(change=changed), self.assertRaises(ValueError):
                check({**row, "image_fetch": {**fetch, **changed}}, ref, "generate")
        with self.assertRaises(ValueError):
            check({**row, "sha": "a"*64}, ref, "generate")

    def test_200_alone_is_not_delivery(self):
        video = next(v for v in run.expand(run.inventory()) if v["id"] == "sora/openai_video/content/GET/none")
        row = dict(http=200, result="bytes", captured=0, released=0, task="succeeded",
                   actions=["GET /v1/videos/@id/content"], sha="a" * 64, length=42, mime="video/mp4")
        run.check_delivery(video, row, "a" * 64, 42)
        for change in (dict(actions=[]), dict(actions=["GET /other"]), dict(result="accepted"),
                       dict(sha="b" * 64), dict(length=0), dict(task="queued"), dict(captured=1),
                       dict(mime="text/plain"), dict(http=True)):
            with self.subTest(change=change), self.assertRaises(ValueError):
                run.check_delivery(video, {**row, **change}, "a" * 64, 42)


if __name__ == "__main__":
    unittest.main()
