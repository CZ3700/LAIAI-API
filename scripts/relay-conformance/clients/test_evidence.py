"""Offline acceptance gates. No binaries, credentials or network required."""
from copy import deepcopy
from pathlib import Path
import json
import subprocess
import sys
from tempfile import TemporaryDirectory
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from evidence import compare, compatible, parse_replays


class EvidenceTests(unittest.TestCase):
    def setUp(self):
        self.activity = {
            "scenario": "read", "attempts": 2, "operations": ["messages", "messages"],
            "transports": ["sse","json"],
            "upstream_terminals": ["tool_use", "end_turn"], "client_terminal": "end_turn",
            "passed": True,
        }
        self.direct = {"target": "direct", "client": "claude-code", "round": 1, "passed": True, "verified_wire": True,
                       "activities": [self.activity]}
        self.candidate = {**deepcopy(self.direct), "target": "candidate"}

    def test_each_activity_must_match(self):
        self.assertTrue(compare(self.direct, self.candidate)["matches"])
        for key, value in [("attempts", 3), ("scenario", "long"), ("operations", ["messages"]),
                           ("transports", ["json","json"]), ("upstream_terminals", ["end_turn"]), ("client_terminal", "truncated"),
                           ("passed", False)]:
            altered = deepcopy(self.candidate)
            altered["activities"][0][key] = value
            result = compare(self.direct, altered)
            self.assertFalse(result["matches"], key)
            self.assertTrue(result["differences"], key)
        self.assertFalse(compare(self.direct, {**self.candidate, "verified_wire": False})["matches"])
        for activities in [[], [self.activity] * 2]:
            self.assertFalse(compare(self.direct, {**self.candidate, "activities": activities})["matches"])

    def test_three_distinct_rounds_and_replay_required(self):
        clients = {"claude-code": ["TestP13ClaudeCodeReplay"]}
        rows = []
        for i in range(1, 4):
            for row in [self.direct, self.candidate]:
                rows.append({**deepcopy(row), "round": i})
        def local(rows, status):
            return compatible(rows, clients, {"TestP13ClaudeCodeReplay": status}, 3)
        self.assertEqual(local(rows, "PASS"), ["claude-code"])
        for status in ["FAIL", "SKIP", "UNKNOWN"]:
            self.assertFalse(local(rows, status))
        self.assertFalse(local(rows[:-1], "PASS"))
        self.assertFalse(local(rows + [rows[-1]], "PASS"))
        rows[-1]["activities"][0]["attempts"] += 1
        self.assertFalse(local(rows, "PASS"))

    def test_missing_duplicate_or_skipped_replay_blocks(self):
        name = "TestP13SDKReplay/Google"
        fixture = f"=== RUN   {name}\n    --- PASS: {name} (0.01s)\n"
        self.assertEqual(parse_replays(fixture, {name}), {name: "PASS"})
        self.assertEqual(parse_replays(fixture.replace("PASS", "FAIL"), {name}), {name: "FAIL"})
        for malformed in ["", fixture * 2, fixture.replace("PASS", "SKIP"),
                          fixture.replace("Google", "Another"), fixture.splitlines()[1]]:
            with self.assertRaises(ValueError):
                parse_replays(malformed, {name})


class FixedReadTests(unittest.TestCase):
    def test_mcp_only_accepts_fixed_empty_call(self):
        program = Path(__file__).resolve().with_name("read_sample.py")
        with TemporaryDirectory() as tmp:
            root = Path(tmp) / "project"
            root.mkdir()
            sample = root / "sample.txt"
            sample.write_text("fixture-314159\n")
            forbidden = root / "other.txt"
            forbidden.write_text("other fixture")
            requests = [{"id": n, "method": "tools/call",
                         "params": {"name": "read_sample", "arguments": value}}
                        for n, value in enumerate([{}, {"file_path": str(forbidden)}, [], 0])]
            data = "".join(json.dumps(entry) + "\n" for entry in requests)
            def invoke():
                return subprocess.run([sys.executable, "-I", program, sample], input=data,
                                      capture_output=True, text=True, timeout=3)
            proc = invoke()
            self.assertEqual(proc.returncode, 0)
            rows = list(map(json.loads, proc.stdout.splitlines()))
            self.assertEqual(len(rows), 4)
            self.assertEqual(rows[0]["result"]["content"], [{"type": "text", "text": "fixture-314159"}])
            self.assertTrue(all("error" in row for row in rows[1:]))
            self.assertNotIn("other fixture", proc.stdout)
            sample.unlink()
            sample.symlink_to(forbidden)
            self.assertNotEqual(invoke().returncode, 0)


if __name__ == "__main__":
    unittest.main()
