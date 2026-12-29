import unittest
import json
from contextlib import redirect_stderr, redirect_stdout
from io import StringIO
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

import gate
from gate import report


class Results(unittest.TestCase):
    def test_postgres_regressions_reject_missing_database_or_another_scope(self):
        for flags, dsn, message in [
                ([], "", "LAIAI_PG_TEST_DSN"),
                (["--workspace"], "unused", "--workspace"),
                (["--items", "M03"], "unused", "--items")]:
            errors = StringIO()
            with self.subTest(flags=flags), redirect_stderr(errors), \
                    patch("sys.argv", ["gate.py", "--pg-regressions", *flags]), \
                    patch.dict("os.environ", LAIAI_PG_TEST_DSN=dsn), \
                    patch("gate.subprocess.Popen") as run:
                with self.assertRaises(SystemExit) as exc:
                    gate.main()
                self.assertEqual(exc.exception.code, 2)
                self.assertIn(message, errors.getvalue())
                run.assert_not_called()

    def test_postgres_regressions_are_separate_from_the_frozen_inventory(self):
        cases = gate.PG_REGRESSIONS
        self.assertEqual(len(cases), 25)
        self.assertEqual(len({(p, name) for _, p, name in cases}), len(cases))
        frozen = gate.inventory()
        self.assertFalse({name for _, _, name in cases} & {name for _, _, name in frozen})
        self.assertEqual(gate.inventory_digest(frozen), gate.CASESET)
        self.assertNotEqual(gate.inventory_digest(cases), gate.CASESET)
        cmd = gate.test_command(cases, race=True, workspace=False)
        self.assertIn("-race", cmd)
        self.assertEqual(cmd[-2:], ["./core/internal/relay", "./core/internal/server"])
        self.assertIn("^(TestPGDailyRecoveryScopes|TestPGRecorderDailyVisibility|"
                      "TestPGRecorderDailyRepairAfterWriteFailure|TestPGMigrationSession|"
                      "TestPGVerifyStartupDoesNotMigrate|TestM03PollMaintenance|"
                      "TestM02AdmissionAfterWait|TestM03PollCommitAfterWait|"
                      "TestM03RenewAfterWait|TestM05DeliveryAfterWait|"
                      "TestP04ResponseAfterWait|TestM07AssetDispatchAfterWait|"
                      "TestM05DeliveryBeforeSend|TestM03LockedSibling|TestM03BatchTail|"
                      "TestM03ProgressWrite|TestM13JournalReceipt|TestPGUsagePosting|"
                      "TestR14PGReserveUsage|TestR14PGReserveUsageBoundary|"
                      "TestR14PGReserveUsageRace|TestR14PGReserveUsageAbort|"
                      "TestPGCredentialRefreshLease|TestE10DispatchPrimaryAuthority|"
                      "TestE10PGDispatchEnrollment)$", cmd)

    def test_postgres_regressions_require_every_selected_case(self):
        cases = gate.PG_REGRESSIONS
        rows = [dict(Package=gate.MODULE + package, Test=test, Action=action)
                for _, package, test in cases for action in ("run", "pass")]
        packages = sorted({row["Package"] for row in rows})
        end = [dict(Package=p, Action="pass") for p in packages]
        self.assertTrue(report(cases, rows + end)["passed"])
        for p in packages:
            self.assertFalse(report(cases, rows + [e for e in end if e["Package"] != p])["passed"])
        self.assertFalse(report(cases, rows[:-2] + end)["passed"])
        self.assertFalse(report(cases, rows[:-1] + [dict(rows[-1], Action="skip")] + end)["passed"])
        child = [dict(Package=rows[-1]["Package"], Test=cases[-1][2] + "/quiet", Action=action)
                 for action in ("run", "skip")]
        self.assertFalse(report(cases, rows[:-1] + child + rows[-1:] + end)["passed"])

    def test_workspace_diagnoses_package_failure_without_a_failing_test(self):
        pkg = gate.MODULE + "server"
        events = [
            dict(Package=pkg, Action="start"),
            dict(Package=pkg, Action="run", Test="TestP01"),
            dict(Package=pkg, Action="pass", Test="TestP01"),
            dict(Package=pkg, Action="output", Output="Authorization: Bearer hidden-value\n"),
            dict(Package=pkg, Action="output", Output="WARNING: DATA RACE\n"),
            dict(Package=pkg, Action="output", Output="  /Users/private/repo/core/internal/server/call.go:54 +0x15\n"),
            dict(Package=pkg, Action="output", Output="testing: race detected outside of test execution\n"),
            dict(Package=pkg, Action="fail"),
        ]
        info = gate.TestEvents()
        result = report([("P01", "server", "TestP01")], info.read(events))
        self.assertFalse(result["passed"])
        self.assertEqual(result["cases"][0]["state"], "package-incomplete")
        summary = info.summary()
        self.assertEqual(summary["packages_without_failed_test"], [pkg])
        self.assertEqual(summary["counts"]["top"], {"run": 1, "pass": 1})
        self.assertEqual(summary["signals"][pkg], ["data-race", "race-outside-test"])
        self.assertEqual(summary["race_frames"][pkg], ["core/internal/server/call.go:54"])
        for text in ["hidden-value", "Authorization", "private", "0x15"]:
            self.assertNotIn(text, json.dumps(summary))

    def test_poll_timing_in_ci_without_raw_output(self):
        top = "TestM03Leases"
        leaf = top + "/1000_without_wakeups"
        sample = "   media_m03_test.go:160: POLL_SAMPLE p95_ns=1950000001 max_ns=2200000000\n"
        pkg = gate.MODULE + "server"

        def results(test, action, *lines, package=pkg):
            info = gate.TestEvents()
            events = [("run", top, ""), ("run", test, "")]
            events.extend(("output", test, line) for line in lines)
            events.append((action, test, ""))
            list(info.read(dict(Package=package, Test=name, Action=kind, Output=msg) for kind, name, msg in events))
            report = info.summary()
            self.assertNotIn("PRIVATE", json.dumps(report))
            return report.get("m03_poll_ns")

        for action in ("pass", "fail"):
            self.assertEqual(results(leaf, action, sample), dict(p95=1950000001, maximum=2200000000))
        for line in (sample + "PRIVATE", "PRIVATE" + sample, sample.replace("160:", "0:"),
                     sample.replace("media_m03", "media_m04"), sample.replace("1950000001", "0"),
                     sample.replace("2200000000", "9999999999999"), sample.replace("2200000000", "42")):
            self.assertIsNone(results(leaf, "fail", line))
        self.assertIsNone(results(leaf + "/PRIVATE", "fail", sample))
        self.assertIsNone(results(leaf, "pass", sample, sample))
        self.assertIsNone(results(leaf, "skip", sample))
        self.assertIsNone(results(leaf, "pass", sample, package=gate.MODULE + "task"))

        lines = [("start", "", ""), ("run", top, ""), ("run", leaf, ""), ("output", leaf, sample),
                 ("fail", leaf, ""), ("fail", top, ""), ("fail", "", "")]
        errors, output = StringIO(), StringIO()
        with redirect_stderr(errors), redirect_stdout(output), \
                patch("sys.argv", ["gate.py", "--items", "M03"]), \
                patch("gate.inventory", return_value=[("M03", "server", top)]), \
                patch("gate.subprocess.check_output", return_value=b""), \
                patch("gate.subprocess.Popen") as run:
            process = run.return_value.__enter__.return_value
            process.stdout = [json.dumps(dict(Package=pkg, Test=t, Action=a, Output=m)) for a, t, m in lines]
            process.returncode = 1
            self.assertEqual(gate.main(), 1)
        self.assertIn("m03-poll tasks=1000 slots=16 p95_ns=1950000001 max_ns=2200000000", output.getvalue())
        self.assertIn("0/1 FAIL", output.getvalue())
        self.assertNotIn("POLL_SAMPLE", output.getvalue() + errors.getvalue())

    def test_failure_location_without_subtest_label_or_log(self):
        pkg, name = gate.MODULE + "server", "TestM01Admission"
        info = gate.TestEvents()
        def e(action, suffix="", **fields):
            return dict(Package=pkg, Test=name+suffix, Action=action, **fields)
        list(info.read([
            e("run"), e("run", "/ok"), e("pass", "/ok"),
            e("run", "/private-label/one"),
            e("output", "/private-label/one", Output="   media_m01_test.go:161: private-answer"),
            e("output", "/private-label/one", Output="   private_label_test.go:10: message"),
            e("fail", "/private-label/one"), e("fail"),
        ]))
        out = info.summary()
        self.assertEqual(out["failures"], [
            dict(package=pkg, test=name, child=2, sites=["media_m01_test.go:161"]),
            dict(package=pkg, test=name, child=0, sites=[]),
        ])
        self.assertNotIn("private", json.dumps(out))

    def test_ci_prints_only_numbered_failure_sites_without_report_file(self):
        top = "TestE09Drain"
        pkg = gate.MODULE + "server"
        sub = top + "/sensitive-label"
        events = [
            ("start", "", ""), ("run", top, ""), ("run", sub, ""),
            ("output", sub, "  drain_test.go:191: sensitive-body"),
            ("output", sub, "  not_in_tree_test.go:200: sensitive-body"),
            ("fail", sub, ""), ("fail", top, ""), ("fail", "", ""),
        ]
        rows = [json.dumps(dict(Package=pkg, Test=test, Action=action, Output=msg))
                for action, test, msg in events]
        errors, output = StringIO(), StringIO()
        with redirect_stderr(errors), redirect_stdout(output), \
                patch("sys.argv", ["gate.py", "--items", "E09"]), \
                patch("gate.inventory", return_value=[("E09", "server", top)]), \
                patch("gate.subprocess.check_output", return_value=b""), \
                patch("gate.subprocess.Popen") as run:
            process = run.return_value.__enter__.return_value
            process.stdout = rows
            process.returncode = 1
            self.assertEqual(gate.main(), 1)
        self.assertIn("TestE09Drain child=1 sites=drain_test.go:191", errors.getvalue())
        self.assertIn("TestE09Drain child=0 sites=-", errors.getvalue())
        self.assertIn("failed-or-incomplete", errors.getvalue())
        self.assertIn("0/1 FAIL", output.getvalue())
        self.assertNotIn("sensitive", errors.getvalue() + output.getvalue())
        self.assertNotIn("not_in_tree", errors.getvalue())

    def test_workspace_distinguishes_skips_children_and_failures(self):
        pkg = gate.MODULE + "server"
        info = gate.TestEvents()
        events = [
            dict(Package=pkg, Test="TestSample", Action="skip"),
            dict(Package=pkg, Test="TestOther/private_payload", Action="fail"),
            dict(Package=pkg, Test="TestOther", Action="fail"),
            dict(Package=pkg, Action="fail"),
            dict(Package="not-a-repo/private_payload", Action="output", Output="panic: private_payload\n"),
        ]
        list(info.read(events))
        summary = info.summary()
        self.assertEqual(summary["packages_without_failed_test"], [])
        self.assertEqual(summary["counts"]["top"], {"skip": 1, "fail": 1})
        self.assertEqual(summary["counts"]["child"], {"fail": 1})
        self.assertNotIn("private_payload", json.dumps(summary))

    def test_workspace_and_selected_have_different_scope(self):
        cases = [("P01", "server", "TestP01Example")]
        flags = gate.test_command(cases, race=True, workspace=True)
        for word in ["-race", "-count=1", "-json", "-timeout=85m", "./core/...", "./relay/..."]:
            self.assertIn(word, flags)
        self.assertNotIn("-run", flags)
        normal = gate.test_command(cases, race=False, workspace=False)
        self.assertIn("^(TestP01Example)$", normal)
        self.assertIn("./core/internal/server", normal)
        self.assertNotIn("-race", normal)
        self.assertNotIn("./core/...", normal)

    def evaluate(self, actions):
        events = ({"Package": "github.com/laiai/laiai-next/core/internal/server",
                   "Test": name, "Action": action} for name, action in actions)
        return report([("P01", "server", "TestP01")], events)["passed"]

    def test_require_run_and_completion(self):
        good = [("TestP01", "run"), ("TestP01", "pass"), ("", "pass")]
        self.assertTrue(self.evaluate(good))
        for sequence in ([], good[1:], good[:-1], good + [("", "fail")],
                         [("TestDifferent", "pass"), ("", "pass")],
                         good + [("TestP01", "pass")]):
            self.assertFalse(self.evaluate(sequence))

    def test_stop_at_first_terminal_event(self):
        for seq in ([("TestP01", "pass"), ("TestP01", "run"), ("", "pass")],
                    [("TestP01", "run"), ("", "pass"), ("TestP01", "pass")],
                    [("TestP01", "run"), ("TestP01", "pass"), ("TestP01/case", "run"),
                     ("TestP01/case", "pass"), ("", "pass")]):
            self.assertFalse(self.evaluate(seq))

    def test_inventory_rejects_same_size_substitutions(self):
        original = (gate.HERE / "cases.tsv").read_text()
        with TemporaryDirectory() as work, patch.object(gate, "HERE", Path(work)):
            f = Path(work) / "cases.tsv"
            f.write_text(original)
            self.assertEqual(len(gate.inventory()), 113)
            for test in ("TestLongStreamMaxDurationCutoff", "TestP01CapabilityIntersection"):
                f.write_text(original.replace(test, test + "Replacement"))
                with self.assertRaises(ValueError):
                    gate.inventory()

    def test_child_cannot_skip(self):
        head = [("TestP01", "run"), ("TestP01/sub", "run")]
        tail = [("TestP01", "pass"), ("", "pass")]
        for action in ("skip", "fail"):
            self.assertFalse(self.evaluate(head + [("TestP01/sub", action)] + tail))
        self.assertFalse(self.evaluate(head + tail))
        self.assertTrue(self.evaluate(head + [("TestP01/sub", "pass")] + tail))


if __name__ == "__main__":
    unittest.main()
