from contextlib import redirect_stderr
from hashlib import sha1
from io import StringIO
from pathlib import Path
from tempfile import TemporaryDirectory
import unittest
from unittest.mock import patch

import history


class HistoricalSources(unittest.TestCase):
    def test_original_and_release_boundaries(self):
        self.assertEqual(set(history.SNAPSHOTS), {"original", "checkout-0fa5bc7e", "main-d1d265d2"})
        self.assertEqual(history.SNAPSHOTS["original"].commit, history.BASE)
        self.assertEqual({k: (s.files, s.tests) for k, s in history.SNAPSHOTS.items()},
                         {"original": (208, 798), "checkout-0fa5bc7e": (205, 788), "main-d1d265d2": (210, 802)})
        for key, spec in history.SNAPSHOTS.items():
            if key != "original":
                self.assertTrue(spec.commit.startswith(key.split("-")[1]))
            self.assertRegex(spec.commit, r"^[a-f0-9]{40}$")
            self.assertRegex(spec.inventory_hash, r"^[a-f0-9]{64}$")

    def test_source_is_pinned_despite_same_sizes(self):
        spec = history.SNAPSHOTS["checkout-0fa5bc7e"]
        with TemporaryDirectory() as tmp, patch("build.run") as run:
            base = Path(tmp)
            files = ["core/x.go", "relay/y.go", "migrations/v.sql", "go.work", "go.work.sum"]
            for name in files:
                (base / name).parent.mkdir(exist_ok=True)
                (base / name).write_bytes(b"x")
            blob = sha1(b"blob 1\0x").hexdigest()
            run.return_value = "".join(f"100644 blob {blob}\t{path}\0" for path in files)
            self.assertEqual(history.verify_source_tree(base, spec.commit), spec.commit)
            self.assertEqual(run.call_args.args[4], spec.commit)
            (base / "migrations/v.sql").write_bytes(b"y")
            with self.assertRaisesRegex(RuntimeError, "legacy source mismatch"):
                history.verify_source_tree(base, spec.commit)
            (base / "migrations/v.sql").write_bytes(b"x")
            (base / "core/new_test.go").touch()
            with self.assertRaisesRegex(RuntimeError, "missing legacy"):
                history.verify_source_tree(base, spec.commit)

    def test_inventory_is_bound_to_names_and_paths(self):
        with TemporaryDirectory() as tmp:
            root = Path(tmp)
            only = root / "fixture_test.go"
            only.write_text("func TestSameCount(t *testing.T) {}\n")
            files = {"core/internal/server/fixture_test.go": only}
            small = history.SNAPSHOTS["original"]._replace(files=1, tests=1)
            with self.assertRaisesRegex(RuntimeError, "inventory digest"):
                history.inventory(files, small)
            with self.assertRaisesRegex(RuntimeError, "inventory"):
                history.inventory(files)

    def test_controls_remain_specific_to_the_original(self):
        for key in ("checkout-0fa5bc7e", "main-d1d265d2"):
            args = ["history.py", "--base", "unused", "--out", "unused", "--snapshot", key, "--valid-inputs"]
            with patch("sys.argv", args), redirect_stderr(StringIO()) as msg, self.assertRaises(SystemExit) as exc:
                history.main()
            self.assertEqual(exc.exception.code, 2)
            self.assertIn("only for the original", msg.getvalue())
