import json
import os
import unittest
from unittest import mock

import idle


class PollingAfterIdle(unittest.TestCase):
    def test_only_the_disposable_workflow_service_can_replace_initdb(self):
        dsn = "postgres://laiai@127.0.0.1:5432/laiai_ci?sslmode=disable"
        settings = dict(GITHUB_ACTIONS="true", PG_SERVICE="a" * 64, LAIAI_PG_TEST_DSN=dsn)
        with mock.patch.object(idle, "run", return_value="postgres (PostgreSQL) 16.16") as run:
            for bad in (dict(GITHUB_ACTIONS=""), dict(PG_SERVICE=""),
                        dict(LAIAI_PG_TEST_DSN=dsn.replace("laiai_ci", "other")),
                        dict(LAIAI_PG_TEST_DSN=dsn.replace("127.0.0.1", "example.invalid")),
                        dict(LAIAI_PG_TEST_DSN=dsn + "&host=example.invalid")):
                with mock.patch.dict(os.environ, {**settings, **bad}), self.assertRaises(ValueError):
                    idle.ci_postgres()
            run.assert_not_called()
            with mock.patch.dict(os.environ, settings):
                self.assertEqual(idle.ci_postgres(), (dsn, "postgres (PostgreSQL) 16.16"))
            run.assert_called_once_with("docker", "exec", settings["PG_SERVICE"], "postgres", "--version")

    def setUp(self):
        self.example = dict(
            entry_ns=998000000, empty_ns=2000000, count=1000, advanced=1000,
            slots=16, first_ns=1010000000, p95_ns=1800000000, max_ns=2130000000,
        )

    def test_uses_existing_scheduler_and_fixture(self):
        loop = (idle.ROOT / idle.LOOP).read_text()
        test = (idle.ROOT / idle.TEST).read_text()
        patched = idle.patch(loop, test)
        self.assertIn("func runTaskLoop(", patched)
        self.assertIn("var early func(context.Context)", patched)
        self.assertNotIn("worker.PollBoundDue", patched)
        self.assertIn("runTaskLoop(runCtx, nil, early,", patched)
        active = idle.patch(loop, test, probe=True)
        self.assertIn("step(ctx, worker.PollBoundDue)", active)
        self.assertIn("runTaskLoop(runCtx, nil, early,", active)
        self.assertIn('t.Errorf("first-poll p95=', patched)
        self.assertEqual(1, patched.count("time.NewTicker(interval)"))
        for wrong in (
            test.replace("PollConcurrency = 16", "PollConcurrency = 32"),
            test.replace("latencies[949] > 2*time.Second", "false"),
            test.replace("1000 without wakeups", "1000"),
            test.replace("attempts != 1000", "false"),
            test.replace("poll_count=1", "poll_count>=1"),
        ):
            with self.assertRaises(ValueError):
                idle.patch(loop, wrong)
        for wrong in ("interval := time.Second", "interval /= 4", "taskSvc.PollBoundDue(requestCtx)",
                      "time.NewTicker(interval)", "runTaskLoop(ctx, taskSvc.WakeChan(), early,", "early(ctx)"):
            with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                idle.patch(loop.replace(wrong, ""), test)

    def test_probe_and_full_scan_observations_are_separate(self):
        early = dict(self.example, entry_ns=248000000, first_ns=260000000)
        self.assertTrue(idle.passed([early] * idle.ROUNDS, 0, probe=True))
        self.assertFalse(idle.passed([early] * idle.ROUNDS, 0))
        self.assertFalse(idle.passed([self.example] * idle.ROUNDS, 0, probe=True))
        for k, v in (("p95_ns", 2000000001), ("entry_ns", 160000000), ("advanced", 999),
                     ("entry_ns", 600000000), ("empty_ns", 0), ("slots", 20)):
            with self.subTest(k=k):
                self.assertFalse(idle.passed([dict(early, **{k: v})] * idle.ROUNDS, 0, probe=True))

    def test_unobserved_or_incomplete_rounds(self):
        a = self.example
        self.assertTrue(idle.passed([a] * idle.ROUNDS, 0))
        self.assertFalse(idle.passed([a] * idle.ROUNDS, 1))
        for rows in ([], [a], [a] * (idle.ROUNDS + 1)):
            self.assertFalse(idle.passed(rows, 0))
        for k, v in (("count", 999), ("slots", 17), ("advanced", 999), ("entry_ns", 1000),
                     ("p95_ns", 2000000001), ("max_ns", 122), ("empty_ns", False),
                     ("first_ns", 450000000)):
            with self.subTest(k=k):
                self.assertFalse(idle.passed([dict(a, **{k: v})] * idle.ROUNDS, 0))
        self.assertTrue(idle.passed([dict(a, p95_ns=2000000000)] * idle.ROUNDS, 0))

    def test_event_filter(self):
        event = {"Action": "output", "Test": idle.LEAF, "Output": "    file.go:1: IDLE_SAMPLE " + json.dumps(self.example) + "\n"}
        self.assertEqual(idle.rows([event]), [self.example])
        self.assertEqual(idle.rows([dict(event, Test="TestSomethingElse"), dict(event, Action="skip")]), [])
        with self.assertRaises(ValueError):
            idle.rows([dict(event, Output="IDLE_SAMPLE not-json")])
