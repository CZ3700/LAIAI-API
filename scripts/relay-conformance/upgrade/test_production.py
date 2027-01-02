import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, call

import production as web


BASE = "a" * 40
TARGET = "b" * 40


class ScopeTests(unittest.TestCase):
    def test_only_exact_web_revisions(self):
        for mode in ("check", "apply", "recover"):
            web.validate_request(mode, TARGET)
        for args in (("exec", TARGET), ("check", TARGET[:12]), ("apply", "origin/main"),
                     ("apply", TARGET + " "), ("recover", TARGET.upper())):
            with self.subTest(args=args), self.assertRaises(RuntimeError):
                web.validate_request(*args)

    def test_changed_paths_are_limited_even_when_changes_are_mixed(self):
        paths = ["web-react/src/market.tsx", "docs/ui-release/change.md", web.ENTRY, web.TEST]
        web.web_only(paths)
        for name in ("migrations/next.sql", "core/main.go", "infra/.env", "infra/Caddyfile",
                     "web-react/package.json", "web-react/src-old/a", "web-react/vite.config.ts",
                     "scripts/relay-conformance/upgrade/rollout_0029.py", "other\nweb-react/src/a"):
            with self.subTest(name=name), self.assertRaises(RuntimeError):
                web.web_only(paths + [name])
        with self.assertRaises(RuntimeError):
            web.web_only(paths[1:])

    def test_expected_role_hashes_use_the_same_override_as_split_rollout(self):
        # 0029 starts the four replicas in verification-only mode. The
        # checked-in default for a new, empty Compose stack is different.
        with tempfile.TemporaryDirectory() as directory:
            tools = Mock()
            release = web.WebRelease(Path(directory), TARGET, tools)
            release.op.dc.return_value = "core core-hash\ncore-admin admin-hash\ncore-worker worker-hash\ncaddy edge-hash"
            self.assertEqual(release.compose_hashes(), {
                "core": "core-hash", "core-admin": "admin-hash",
                "core-worker": "worker-hash", "caddy": "edge-hash",
            })
            release.op.dc.assert_called_once_with(
                "config", "--hash=*", env={"LAIAI_MIGRATION_MODE": "verify"})

    def test_runtime_mode_and_other_configuration_must_still_match(self):
        with tempfile.TemporaryDirectory() as directory:
            tools = Mock(CONTAINERS={"core": ("gateway",)}, APP={"core": "gateway"})
            release = web.WebRelease(Path(directory), TARGET, tools)
            release.compose_hashes = Mock(return_value={"core": "expected"})
            release.op.dc.return_value = "gateway"
            labels = {"com.docker.compose.config-hash": "expected"}
            tools.inspect.return_value = {
                "Config": {"Labels": labels}, "Id": "gateway", "Image": "current",
                "State": {"Running": True, "Health": {"Status": "healthy"}, "StartedAt": "start"},
            }
            for settings in ({}, {"LAIAI_MIGRATION_MODE": "auto"}):
                tools.environment.return_value = settings
                with self.assertRaisesRegex(RuntimeError, "migration mode drift"):
                    release.stack()
            tools.environment.return_value = {"LAIAI_MIGRATION_MODE": "verify"}
            labels["com.docker.compose.config-hash"] = "changed"
            with self.assertRaisesRegex(RuntimeError, "configuration drift"):
                release.stack()
            tools.app_ready.assert_not_called()

    def test_assets_are_immutable_and_both_generations_survive_recovery(self):
        old = {"a.js": "old", "common.css": "same"}
        combined = {**old, "b.js": "new"}
        web.verify_assets(old, combined, combined)
        for current, fallback in ((old, combined), (combined, old), ({"b.js": "new"}, combined),
                                  ({**combined, "a.js": "changed"}, combined),
                                  (combined, {**combined, "common.css": "changed"})):
            with self.subTest(current=current), self.assertRaises(RuntimeError):
                web.verify_assets(old, current, fallback)


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)
        (self.root / ".git").mkdir()
        self.tools = Mock()
        self.tools.image_id.side_effect = lambda image: image
        self.tools.inspect.return_value = {"State": {"Running": True}}
        self.release = web.WebRelease(self.root, TARGET, self.tools)
        self.state = {"target": TARGET, "base": BASE, "old": "old", "new": "new", "rescue": "rescue",
                      "stack": {"instances": ["core-1", "core-2"]}, "entries": ["/assets/a.js", "/assets/b.js"]}
        self.state["stack"].update(env="known", config={"caddy": "known"})
        self.release.compose_hashes = Mock(return_value={"caddy": "known"})
        self.release.env_digest = Mock(return_value="known")
        self.release.stack = Mock(return_value=self.state["stack"])
        self.release.edge = Mock(return_value="old")
        self.release.confirm = Mock()
        self.release.switch = Mock()
        self.release.revision = Mock(return_value=BASE)
        self.release.advance = Mock()
        self.release.save(self.state, "ready")

    def run_mode(self, mode):
        self.release.execute(mode)

    def test_no_switch_without_exact_preflight_and_no_redeploy(self):
        self.release.record.unlink()
        with self.assertRaises(RuntimeError):
            self.run_mode("apply")
        self.release.save(self.state, "ready")
        self.run_mode("apply")
        self.release.switch.assert_called_once_with("new")
        self.release.advance.assert_called_once()
        self.assertEqual(self.release.read()["phase"], "active")
        self.release.edge.return_value = "new"
        self.release.revision.return_value = TARGET
        self.run_mode("apply")
        self.release.switch.assert_called_once()

    def test_stop_on_unexpected_stack_or_checkout_before_switch(self):
        for value in ("changed stack", "changed edge", "changed tree"):
            with self.subTest(value=value):
                self.release.stack.return_value = {} if value == "changed stack" else self.state["stack"]
                self.release.edge.return_value = "unrelated" if value == "changed edge" else "old"
                self.release.revision.return_value = "c" * 40 if value == "changed tree" else BASE
                with self.assertRaises(RuntimeError):
                    self.run_mode("apply")
                self.release.switch.assert_not_called()

    def test_interrupted_switch_can_restore_missing_edge_only_for_its_record(self):
        self.release.save(self.state, "switching")
        self.release.edge.return_value = "unrelated"
        with self.assertRaises(RuntimeError):
            self.run_mode("recover")
        self.release.switch.assert_not_called()
        self.release.edge.return_value = None
        self.run_mode("recover")
        self.assertEqual(self.release.read()["phase"], "restored")
        self.release.switch.assert_called_once_with("rescue")
        self.release.edge.return_value = "rescue"
        self.run_mode("recover")
        self.release.switch.assert_called_once()
        self.release.advance.assert_not_called()

    def test_git_failure_restores_compatible_edge_and_keeps_failure_visible(self):
        self.release.advance.side_effect = RuntimeError("ff stopped")
        self.release.edge.side_effect = ["old", "new"]
        with self.assertRaises(RuntimeError):
            self.run_mode("apply")
        self.assertEqual(self.release.switch.call_args_list, [call("new"), call("rescue")])
        self.assertEqual(self.release.read()["phase"], "restored")

    def test_missing_recovery_image_blocks_first_switch(self):
        self.tools.image_id.side_effect = ["new", RuntimeError("missing")]
        with self.assertRaises(RuntimeError):
            self.run_mode("apply")
        self.release.switch.assert_not_called()
        self.assertEqual(self.release.read()["phase"], "ready")

    def test_recovery_refuses_drifted_configuration(self):
        self.release.save(self.state, "switching")
        self.release.env_digest.return_value = "modified"
        with self.assertRaises(RuntimeError):
            self.run_mode("recover")
        self.release.switch.assert_not_called()
        self.release.env_digest.return_value = "known"
        self.release.compose_hashes.return_value = {}
        with self.assertRaises(RuntimeError):
            self.run_mode("recover")
        self.release.switch.assert_not_called()

    def test_failed_restore_remains_recoverable(self):
        self.release.switch.side_effect = RuntimeError("edge paused")
        self.release.edge.side_effect = ["old", None]
        with self.assertRaises(RuntimeError):
            self.run_mode("apply")
        self.assertEqual(self.release.read()["phase"], "switching")


if __name__ == "__main__":
    unittest.main()
