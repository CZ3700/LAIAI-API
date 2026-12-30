import json
from pathlib import Path
import tempfile
import unittest

import run


class Runner(unittest.TestCase):
    def test_only_overlay_nonexistent_test_files(self):
        with tempfile.TemporaryDirectory() as dest:
            work = Path(dest)
            for arm, folder in (("laiai", "core/internal/server"), ("new_api", "router")):
                source = work / arm
                target = source / folder
                target.mkdir(parents=True)
                overlay, package = run.overlay(work, source, arm)
                self.assertEqual(package, "./" + folder)
                mapped = json.loads(overlay.read_text())["Replace"]
                self.assertEqual(len(mapped), 2)
                for name in mapped:
                    self.assertTrue(name.endswith("_test.go"))
                    self.assertEqual(Path(name).parent, target)
                    self.assertFalse(Path(name).exists())
                Path(next(iter(mapped))).touch()
                with self.assertRaises(ValueError):
                    run.overlay(work, source, arm)

    def test_runtime_and_build_environment_do_not_inherit_credentials(self):
        root = Path("/tmp/g2media-check")
        env = run.gateway_env(root, "http://127.0.0.1:55550", "default", 5)
        self.assertEqual(env["HOME"], str(root))
        self.assertEqual(env["GOMAXPROCS"], "2")
        for key in ("HTTP_PROXY", "HTTPS_PROXY", "LAIAI_DSN", "LAIAI_PG_TEST_DSN", "SQL_DSN", "PGHOST",
                    "REDIS_URL", "DATABASE_URL", "OPENAI_API_KEY"):
            self.assertNotIn(key, env)
            self.assertNotIn(key, run.BUILD_ENV)
        self.assertEqual(run.BUILD_ENV["GOPROXY"], "off")
        self.assertEqual(run.BUILD_ENV["GOTOOLCHAIN"], "local")
        for origin in ("http://127.0.0.1:80", "http://example.invalid:4321", "file:///tmp/u"):
            with self.assertRaises(ValueError):
                run.gateway_env(root, origin, "default", 5)

    def test_registered_build_and_metadata(self):
        self.assertEqual(run.build.NEW, "0143253591179419b6a1a374ee8e350018dd6c66")
        self.assertEqual(run.build.TOOLCHAIN, "go1.26.12")
        self.assertEqual(len(run.harness_digest()), 64)
        with self.assertRaises(ValueError):
            run.check_inputs({"reference": "not-a-pinned-release"})

    def test_test_output_is_projected_without_raw_text(self):
        buf = b"random password\nserver.go:43: secret value\n"
        self.assertEqual(run.safe_markers(buf), ["server.go:43"])
        with self.assertRaises(ValueError):
            run.check_test_output(["PASS"])
        run.check_test_output(["=== RUN   TestG2MediaComparison", "--- PASS: TestG2MediaComparison"])
        with self.assertRaises(ValueError):
            run.check_test_output(["=== RUN   TestG2MediaComparison", "--- SKIP: TestG2MediaComparison"])


if __name__ == "__main__":
    unittest.main()
