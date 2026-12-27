"""Offline acceptance gates. No binaries, credentials or network required."""
from copy import deepcopy
from pathlib import Path
import json
import subprocess
import sys
from tempfile import TemporaryDirectory
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parent))
from evidence import compare, compatible, parse_replays, separate_generations, compare_generations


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



class PrewarmEvidenceTests(unittest.TestCase):
    def row(self, target, prewarm=False):
        count = 4 if prewarm else 3
        activity = {"scenario": "read_compact_continue", "passed": True, "attempts": count,
                    "operations": ["responses"] * count, "transports": ["ws"] * count,
                    "upstream_terminals": ["completed"] * count, "client_terminal": "turn.completed"}
        base = {"model": "gpt-4o-mini", "op": "responses", "transport": "ws",
                "socket_id": 8, "terminal": "completed", "fields": [], "store": False,
                "output_items": 1, "input_tokens": 35, "output_tokens": 5, "total_tokens": 40}
        wire = [
            {**base, "response_id": "resp_read", "phase": "read", "tool": "mcp__fixture",
             "previous": "resp_seed" if prewarm else None},
            {**base, "response_id": "resp_compact", "phase": "compact", "previous": "resp_read",
             "result": True, "results": ["call_sample"], "input_types": ["compaction_trigger"]},
            {**base, "response_id": "resp_done", "phase": "finish", "compact": True, "previous": None},
        ]
        if prewarm:
            wire.insert(0, {**base, "fields": ["generate"], "generate": False, "previous": None,
                            "phase": "prewarm", "response_id": "resp_seed", "prewarm_supported": True,
                            "output_items": 0, "input_tokens": 0, "output_tokens": 0, "total_tokens": 0})
        row = {"client": "codex-ws", "target": target, "round": 1, "passed": True, "verified_wire": not prewarm,
               "wire": wire, "activities": [activity], "tool_count": 1}
        if target == "candidate":
            row["verified_client_transport"] = True
            row["gateway"] = [{"path": "/v1/responses", "ws": True, "connection": "ws1", "prewarm_declared": True}]
            row["ledger"] = [{"request_id": f"log_{i}", "status": "success", "usage_source": "upstream",
                              "connection": "ws1", "model": item["model"], "input_tokens": item["input_tokens"],
                              "output_tokens": item["output_tokens"], "cost_usd": "0" if item["output_tokens"] == 0 else "0.001"}
                             for i, item in enumerate(wire)]
        return row

    def test_preserve_raw_and_compare_only_proven_generations(self):
        for first, second in [(False, True), (True, False), (True, True)]:
            direct, candidate = self.row("direct", first), self.row("candidate", second)
            original = deepcopy(candidate)
            raw = compare(direct, candidate)
            self.assertFalse(raw["matches"])
            if first != second:
                self.assertIn("attempts", {d["field"] for d in raw["differences"]})
            split = separate_generations(candidate)
            self.assertEqual(len(split["prewarms"]), int(second))
            self.assertEqual(split["generation_activities"][0]["attempts"], 3)
            self.assertTrue(split["verified_generation_wire"])
            self.assertTrue(compare_generations(direct, candidate)["matches"])
            self.assertEqual(original, candidate)
            self.assertTrue(compatible([direct, candidate], {"codex-ws": ["prewarm"]}, {"prewarm": "PASS"}, 1))
            self.assertFalse(compatible([direct, candidate], {"codex-ws": ["prewarm"]}, {"prewarm": "FAIL"}, 1))

    def test_reject_missing_or_billable_prewarm(self):
        direct = self.row("direct")
        for area, i, key, replacement in [
            ("wire", 0, "fields", []), ("wire", 0, "generate", True), ("wire", 0, "generate", 0),
            ("wire", 0, "terminal", "failed"), ("wire", 0, "store", True), ("wire", 0, "output_items", 1),
            ("wire", 0, "output_tokens", 1), ("wire", 0, "input_tokens", 1), ("wire", 0, "total_tokens", 1),
            ("wire", 0, "prewarm_supported", False), ("wire", 0, "socket_id", 12),
            ("wire", 0, "previous", "resp_other"), ("wire", 0, "response_id", ""),
            ("wire", 1, "previous", "resp_other"), ("wire", 1, "generate", False),
            ("wire", 1, "transport", "sse"), ("wire", 2, "previous", "resp_other"),
            ("wire", 3, "response_id", "resp_seed"), ("wire", 3, "compact", False),
            ("gateway", 0, "prewarm_declared", False), ("gateway", 0, "ws", False),
            ("ledger", 0, "usage_source", "estimated"), ("ledger", 0, "cost_usd", "0.000001"),
            ("ledger", 0, "input_tokens", 1), ("ledger", 0, "status", "upstream_error"),
            ("ledger", 0, "connection", "ws2"), ("ledger", 1, "request_id", "log_0"),
            ("ledger", 1, "output_tokens", 6), ("ledger", 1, "cost_usd", "0"),
            ("activities", 0, "attempts", 3), ("activities", 0, "client_terminal", "other"),
        ]:
            candidate = self.row("candidate", True)
            candidate[area][i][key] = replacement
            self.assertFalse(compare_generations(direct, candidate)["matches"], (area, i, key))
            self.assertFalse(compatible([direct, candidate], {"codex-ws": ["p"]}, {"p": "PASS"}, 1))
        candidate = self.row("candidate", True)
        del candidate["ledger"]
        self.assertFalse(compare_generations(direct, candidate)["matches"])

    def test_python_ws_control_cannot_substitute_or_reorder_ledger_ids(self):
        direct, candidate = self.row("direct"), self.row("candidate", True)
        for row in (direct, candidate):
            row["client"] = "openai-python-ws-control"
            row["activities"][0]["client_terminal"] = "response.completed"
            row["response_ids"] = [event["response_id"] for event in row["wire"]]
            row["request_ids"] = [entry["request_id"] for entry in row.get("ledger", [])]
            row["generate_false"] = row["target"] == "candidate"
        self.assertFalse(compare(direct, candidate)["matches"])
        self.assertTrue(compare_generations(direct, candidate)["matches"])
        for field in ("request_ids", "response_ids"):
            changed = deepcopy(candidate)
            changed[field].reverse()
            self.assertFalse(compare_generations(direct, changed)["matches"])

    def test_extra_generation_or_duplicate_prewarm_cannot_disappear(self):
        direct = self.row("direct")
        for index in range(4):
            candidate = self.row("candidate", True)
            candidate["wire"].append(deepcopy(candidate["wire"][index]))
            self.assertFalse(compare_generations(direct, candidate)["matches"])
        for candidate in [self.row("candidate"), self.row("candidate", True)]:
            candidate["wire"].append(deepcopy(candidate["wire"][-1]))
            candidate["verified_wire"] = True
            self.assertFalse(compare_generations(direct, candidate)["matches"])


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
