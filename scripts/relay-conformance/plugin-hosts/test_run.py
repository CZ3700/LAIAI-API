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
