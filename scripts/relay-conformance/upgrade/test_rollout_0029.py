import subprocess
import tempfile
import unittest
from pathlib import Path
from unittest.mock import Mock, call, patch

import rollout_0029 as r


class RolloutChecks(unittest.TestCase):
    def test_primary_must_be_same_as_backup(self):
        r.verify_db_target("postgres://laiai@postgres:5432/laiai?sslmode=disable")
        for altered in ("other:5432/laiai", "postgres:5432/other", "postgres:5433/laiai",
                        "postgres/laiai?host=other", "postgres/laiai?search_path=other"):
            with self.subTest(altered=altered), self.assertRaises(RuntimeError):
                r.verify_db_target("postgres://laiai@" + altered)

    def test_bad_exit_or_lost_usage_blocks_migration(self):
        for code, tail in ((143, b"bye"), (0, b"shutdown incomplete"),
                           (0, b"key usage drain incomplete; manual reconciliation required\nbye"),
                           (0, b""), (0, b"bye")):
            with self.subTest(code=code, tail=tail), patch.object(r, "inspect") as meta, \
                    patch.object(subprocess, "run") as proc:
                meta.return_value = {"State": {"Running": False, "ExitCode": code, "OOMKilled": False}}
                proc.return_value = subprocess.CompletedProcess([], 0, stdout=tail)
                if code == 0 and tail == b"bye":
                    r.stop_clean("worker", "0")
                else:
                    with self.assertRaises(RuntimeError):
                        r.stop_clean("worker", "0")

    def test_caddy_must_be_healthy_on_real_listener(self):
        item = {"Id": "one", "Image": "web", "State": {"Running": True}, "RestartCount": 0,
                "Config": {"Env": ["LAIAI_DOMAIN=origin.example.org"]}}
        with patch.object(r, "inspect", return_value=item), patch.object(r, "check_caddy_config"), \
                patch.object(r, "run", return_value="503") as run:
            with self.assertRaises(RuntimeError):
                r.check_live_edge("web", ("/old", "/new"))
            args = run.call_args[0]
            self.assertIn("origin.example.org:443:127.0.0.1", args)
            self.assertNotIn("-k", args)

    def test_secret_stays_out_of_build_and_errors(self):
        with patch.dict(r.os.environ, {"LAIAI_BACKUP_PASSPHRASE": "sample"}), \
                patch.object(subprocess, "run") as proc:
            proc.return_value = subprocess.CompletedProcess([], 1, stdout=b"sample", stderr=b"sample")
            with self.assertRaises(RuntimeError) as err:
                r.run("docker", "build", ".")
            self.assertNotIn("sample", str(err.exception))
            self.assertNotIn("LAIAI_BACKUP_PASSPHRASE", proc.call_args.kwargs["env"])


class ReleaseBoundaries(unittest.TestCase):
    def setUp(self):
        root = tempfile.TemporaryDirectory()
        self.addCleanup(root.cleanup)
        live = Path(root.name)
        (live / "infra").mkdir()
        (live / "infra/.env").touch()
        (live / "infra/Caddyfile").touch()
        self.rel = r.Rollout(live, "1" * 40, live / "backup")
        self.rel.archive.mkdir()
        self.rel.old = {"caddy": "old"}
        self.rel.next = {"caddy": "new"}
        self.rel.fallback = {"core": "compatible"}
        self.rel.entries = ("/old", "/new")
        for name in ("log", "app_ready", "check_live_edge", "layout", "quiet", "tag"):
            self.replace(r, name)
        self.replace(r.time, "sleep")
        for name in ("prepare", "check", "fence", "fenced", "stop_apps", "backup", "migrate",
                     "start_apps", "verify_roles", "probe", "switch_edge", "forward", "restore_edge"):
            self.replace(self.rel, name)

    def replace(self, obj, name):
        current = patch.object(obj, name)
        value = current.start()
        self.addCleanup(current.stop)
        return value

    def test_pending_after_stop_allows_pre_migration_recovery(self):
        r.quiet.side_effect = [None, RuntimeError("busy")]
        with patch.object(r, "git", return_value=r.BASE), patch.object(r, "run", return_value=""), \
                patch.object(r, "psql", return_value="28"), self.assertRaisesRegex(RuntimeError, "busy"):
            self.rel.deploy()
        self.rel.migrate.assert_not_called()
        self.rel.start_apps.assert_called_once_with(self.rel.old)
        self.rel.restore_edge.assert_called_once()

    def test_bad_probe_after_migration_preserves_new_database(self):
        self.rel.probe.side_effect = RuntimeError("probe")
        with patch.object(r, "git", return_value=r.BASE), patch.object(r, "run", return_value=""), \
                patch.object(r, "psql", return_value="29"), self.assertRaisesRegex(RuntimeError, "probe"):
            self.rel.deploy()
        self.assertEqual(self.rel.start_apps.call_args_list, [call(self.rel.next), call(self.rel.fallback)])
        self.rel.restore_edge.assert_called_once()
        self.rel.forward.assert_not_called()

    def test_failure_after_fast_forward_never_restores_snapshot(self):
        self.rel.switch_edge.side_effect = RuntimeError("edge")
        with patch.object(r, "git", side_effect=[r.BASE, "", "", self.rel.target, self.rel.target]):
            self.rel.deploy()
        self.rel.forward.assert_called_once()
        self.rel.restore_edge.assert_not_called()
        self.assertEqual(self.rel.backup.call_args_list, [call(28), call(29)])

    def test_serving_roles_keep_compose_stop_grace(self):
        self.rel.dc = Mock()
        with patch.object(r, "run", return_value="0"), patch.object(r, "stop_clean") as clean:
            r.Rollout.stop_apps(self.rel)
        self.assertEqual([c.args for c in self.rel.dc.call_args_list],
                         [("stop", "core", "core-admin"), ("stop", "core-worker")])
        self.assertGreater(self.rel.dc.call_args_list[0].kwargs["timeout"], 630)
        self.assertEqual(clean.call_count, 4)

    def test_verified_edge_is_not_replaced_when_backend_unavailable(self):
        r.check_live_edge.side_effect = RuntimeError("status")
        meta = {"Image": "new", "State": {"Running": True}}
        with patch.object(r, "inspect", return_value=meta), patch.object(r, "check_primary"), \
                patch.object(r, "run", return_value="one"), patch.object(r, "entry"), \
                self.assertRaisesRegex(RuntimeError, "status"):
            r.Rollout.forward(self.rel)
        self.assertEqual(r.check_live_edge.call_count, 5)
        self.rel.switch_edge.assert_not_called()

    def test_interrupted_before_ff_restores_old_tree_after_migration(self):
        manifest = dict(base=r.BASE, target=self.rel.target, previous=self.rel.old, next=self.rel.next,
                        data={"postgres": "db", "redis": "db"}, rescue=self.rel.fallback,
                        config=self.rel.dotenv.hex())
        (self.rel.archive / "images.json").write_text(r.json.dumps(manifest))
        for marker in ("fencing", "stopping"):
            (self.rel.archive / marker).touch()
        with patch.object(r, "git", side_effect=[r.BASE, self.rel.target, ""]), \
                patch.object(r, "inspect", return_value={"Id": "db"}), \
                patch.object(r, "psql", return_value="29"), patch.object(r, "run", return_value=""):
            self.rel.resume()
        self.rel.start_apps.assert_called_once_with(self.rel.fallback)
        self.rel.restore_edge.assert_called_once()
        self.rel.forward.assert_not_called()

    def test_resume_reuses_only_complete_verified_archives(self):
        directory = self.rel.archive / "backup-29-verified"
        directory.mkdir()
        file = directory / "laiai-1.sql.gz.enc"
        file.write_bytes(b"test")
        (directory / "SHA256SUMS").write_text(r.checksum(file))
        with patch.dict(r.os.environ, {"LAIAI_BACKUP_PASSPHRASE": ""}), patch.object(r, "run") as run:
            r.Rollout.backup(self.rel, 29)
            file.write_bytes(b"changed")
            with self.assertRaisesRegex(RuntimeError, "passphrase"):
                r.Rollout.backup(self.rel, 29)
            run.assert_not_called()
