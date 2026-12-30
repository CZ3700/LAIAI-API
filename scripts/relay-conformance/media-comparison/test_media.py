"""Small offline checks. None of these tests starts a gateway or a database."""
import base64
import copy
import json
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import run
import workload as w


class MediaVectors(unittest.TestCase):
    def test_redis_multicall_keeps_server_name(self):
        with TemporaryDirectory() as folder:
            server = Path(folder, "redis-server")
            check = server.with_name("redis-check-rdb")
            check.touch()
            server.symlink_to(check)
            argv = ["run.py", folder, "--new-api", folder, "--pg-bin", folder,
                    "--ffmpeg", "ffmpeg", "--redis", str(server)]
            with patch("sys.argv", argv), patch.object(run, "collect", return_value={"counts": {}}) as collect:
                run.main()
                self.assertEqual(collect.call_args.args[0].redis, server)

    def test_no_targets_outside_ephemeral_loopback(self):
        self.assertEqual(w.port("http://127.0.0.1:32123"), 32123)
        for url in ("http://127.0.0.1:80", "https://127.0.0.1:1234", "http://127.0.0.1:65536",
                    "http://localhost:4000", "http://127.0.0.1:5555/path", "http://example.invalid:9000"):
            with self.subTest(url=url), self.assertRaises(ValueError):
                w.port(url)

    def test_binary_validation_uses_decoded_ordered_outputs(self):
        images = [w.png(19), w.png(210)]
        self.assertEqual([w.decode_png(x) for x in images], [19, 210])
        for malformed in (b"", images[0][:-4], images[1][:32] + images[0][35:]):
            with self.assertRaises(ValueError):
                w.decode_png(malformed)
        items = [{"b64_json": base64.b64encode(x).decode()} for x in images]
        self.assertEqual(w.image_hashes(items), [w.sha(x) for x in images])
        self.assertNotEqual(w.image_hashes(items[::-1]), w.image_hashes(items))
        self.assertEqual(w.image_hashes([{}, "x", {"b64_json": "eA=="}]), ["invalid"] * 3)

    def test_multipart_matches_fields_and_file_order(self):
        req = w.request("edit.ok", "submit")
        got = w.parse_form(req.mime, req.body)
        self.assertEqual([f[0] for f in got["files"]], ["image[]", "image[]", "mask"])
        self.assertEqual(got["fields"]["n"], "2")
        self.assertEqual(w.validate_body(req, req.mime, req.body), [])
        for modified in (req.body.replace(b"mask.png", b"wrong.png"),
                         req.body.replace(b"image/png", b"text/plain", 1),
                         req.body.replace(b"\r\n2\r\n", b"\r\n1\r\n"),
                         req.body.replace(b"\r\n--", b"\r\n!--", 1)):
            self.assertTrue(w.validate_body(req, req.mime, modified))
        audio = w.request("transcribe.ok", "submit")
        self.assertEqual(w.parse_form(audio.mime, audio.body)["files"][0][3], w.sha(w.WAVE))
        for mime, mismatch in ((b"application/octet-stream", "generic_file_mime"), (b"text/plain", "file_mime")):
            wire = audio.body.replace(b"audio/wav", mime)
            self.assertEqual(w.validate_body(audio, audio.mime, wire), [mismatch])

    def test_request_semantics_allow_wire_reordering_only(self):
        req = w.request("video.ok", "submit")
        body = json.loads(req.body)
        body["seconds"] = 4
        self.assertEqual(w.validate_body(req, "application/json; charset=utf-8", json.dumps(body).encode()), [])
        for field in ("model", "seconds", "prompt", "size"):
            other = copy.copy(body)
            del other[field]
            self.assertTrue(w.validate_body(req, req.mime, json.dumps(other).encode()))
        self.assertTrue(w.validate_body(req, req.mime, b'{"model":"x",' + req.body[1:]))
        self.assertTrue(w.validate_body(req, "text/plain", req.body))

    def test_client_repeat_payload_and_key_are_predeclared(self):
        original, repeat, conflict = [w.request("video.idempotent", s) for s in ("submit", "repeat", "conflict")]
        self.assertEqual(original, repeat)
        self.assertTrue(original.key)
        self.assertEqual(original.key, conflict.key)
        self.assertNotEqual(original.body, conflict.body)
        self.assertFalse(w.request("video.unkeyed", "submit").key)
        self.assertEqual(w.request("video.lost", "submit"), w.request("video.lost", "repeat"))
        self.assertEqual(len(w.CASES), len(set(w.CASES)))
        self.assertIn("video.cancelled", w.CASES)
        self.assertIn("video.upload", w.CASES)
        self.assertIn("video.remix", w.CASES)


if __name__ == "__main__":
    unittest.main()
