import unittest
from io import StringIO
from unittest.mock import patch

import history as h


class IsolatedServerHistory(unittest.TestCase):
    def setUp(self):
        self.pkg = h.MODULE + "core/internal/server"
        self.other = h.MODULE + "core/internal/relay"
        self.keys = {self.pkg + ":TestEarly", self.pkg + ":TestLate", self.other + ":TestOther"}
        self.events = []
        self.segments = []
        for module, name, result in ((self.other, "TestOther", "pass"),
                                     (self.pkg, "TestEarly", "fail"),
                                     (self.pkg, "TestLate", "pass")):
            self.events.extend([
                {"Package": module, "Action": act, "Test": label}
                for act, label in (("start", ""), ("run", name), (result, name), (result, ""))
            ])
            self.segments.append({"count": 4, "code": int(result == "fail")})

    def review(self, events=None, code=1):
        raw = self.events if events is None else events
        return h.grade_isolated(iter(raw), self.keys, code, self.segments)

    def test_failed_call_survives_later_success(self):
        outcome = self.review()
        self.assertEqual(set(outcome), self.keys)
        self.assertEqual(outcome[self.pkg + ":TestEarly"]["status"], "fail")
        self.assertEqual(outcome[self.pkg + ":TestLate"]["status"], "pass")
        with self.assertRaises(RuntimeError):
            self.review(code=0)

    def test_missing_replayed_or_reordered_segment_never_counts(self):
        for raw in (self.events[4:], self.events[:8], self.events * 2,
                    self.events[:4] + self.events[8:] + self.events[4:8],
                    self.events[:4] + self.events[8:] * 2):
            with self.subTest(n=len(raw)), self.assertRaises(RuntimeError):
                self.review(raw)

    def test_segment_code_and_length_must_match(self):
        self.segments[1]["code"] = 0
        with self.assertRaises(RuntimeError):
            self.review()
        self.segments[1] = {"code": 1, "count": 3}
        with self.assertRaises(RuntimeError):
            self.review()
        self.segments.pop()
        with self.assertRaises(RuntimeError):
            self.review()

    def test_enumeration_preserves_the_overlay_without_vcs_stamping(self):
        options = ["-tags=sonic", "-p=1", "-overlay=fixture.json"]
        packages = self.other + "\n" + self.pkg + "\n"
        with patch.object(h.subprocess, "check_output", return_value=packages) as run:
            self.assertEqual(h.list_packages("/copy", {}, options), [self.other, self.pkg])
        run.assert_called_once_with(
            ["go", "list", "-buildvcs=false", *options, "./core/...", "./relay/..."],
            env={}, cwd="/copy", text=True,
        )
        self.assertNotIn("-buildvcs=false", options)

    def test_default_archive_and_control_modes_do_not_opt_in(self):
        for key in ("original", "main-d1d265d2"):
            argv = ["history", "--base", ".", "--out", ".", "--snapshot", key, "--isolate-server"]
            with patch("sys.argv", argv), patch("sys.stderr", new=StringIO()) as msg, self.assertRaises(SystemExit):
                h.main()
            self.assertIn("only for checkout-0fa5bc7e", msg.getvalue())
