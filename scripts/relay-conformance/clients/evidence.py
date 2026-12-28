"""Pure gates used by the isolated client runner and offline regression tests."""
from collections import Counter
from decimal import Decimal, InvalidOperation
from itertools import zip_longest
import re


def parse_replays(output, required):
    """Allow an observed test failure. Missing, skipped or repeated tests block the run."""
    ran = Counter(re.findall(r"^=== RUN\s+(\S+)\s*$", output, re.MULTILINE))
    ended = re.findall(r"^[ \t]*--- (PASS|FAIL|SKIP): (\S+) \(", output, re.MULTILINE)
    result = {}
    for name in sorted(required):
        states = [status for status, test in ended if test == name]
        if ran[name] != 1 or len(states) != 1 or states[0] == "SKIP":
            raise ValueError("incomplete replay " + name)
        result[name] = states[0]
    return result


def compare(direct, observed):
    """Compare in execution order, including extra attempts and changed client terminals."""
    differences = []
    for key in ("verified_wire", "verified_client_transport"):
        expected = direct.get(key, key == "verified_client_transport")
        returned = observed.get(key, key == "verified_client_transport")
        if not expected or expected != returned:
            differences.append({"field": key, "direct": expected, "actual": returned})
    original, actual = direct["activities"], observed["activities"]
    if not original or not actual:
        differences.append({"field": "activities", "direct": len(original), "actual": len(actual)})
    for i, (want, got) in enumerate(zip_longest(original, actual, fillvalue={})):
        for key in ("scenario", "passed", "attempts", "operations", "transports",
                    "upstream_terminals", "client_terminal"):
            expected, returned = want.get(key), got.get(key)
            if expected != returned or expected is None or (key == "passed" and not expected):
                differences.append({"index": i, "field": key, "direct": expected, "actual": returned})
    return {"matches": not differences, "differences": differences}



WS_CONTROL = "openai-python-ws-control"
WS_FLOWS = ("codex-ws", WS_CONTROL)
BLOCKED_TOOLS = {"function.exec_command", "function.write_stdin", "function.view_image",
                 "function.shell", "function.shell_command", "function.apply_patch"}


def verify_compaction_flow(client, target, active, parent=None):
    """Exactly one read, one remote compaction and one response using the opaque window."""
    if [r.get("phase") for r in active] != ["read", "compact", "finish"]:
        return False
    first, compact, final = active
    ws = client in WS_FLOWS
    if not all(r.get("op") == "responses" and r.get("transport") == ("ws" if ws else "sse")
               and r.get("terminal") == "completed" and r.get("store") is False
               and r.get("generate") is not False and r.get("model") == "gpt-4o-mini"
               and not BLOCKED_TOOLS.intersection(r.get("tools") or []) for r in active):
        return False
    if ws and target == "candidate" and any("stream" in r["fields"] for r in active):
        return False
    ids = [r.get("response_id") for r in active]
    if not all(isinstance(value, str) and value for value in ids) or len(set(ids)) != 3 or parent in ids:
        return False
    return (first.get("previous") == parent
            and first.get("tool") in ("mcp__fixture", "mcp__fixture__read_sample")
            and compact.get("result") is True and compact.get("results") == ["call_sample"]
            and "compaction_trigger" in (compact.get("input_types") or [])
            and compact.get("previous") == (first["response_id"] if ws else None)
            and final.get("compact") is True and final["previous"] is None)


def _same_activity(activity, wire, client):
    terminal = "response.completed" if client == WS_CONTROL else "turn.completed"
    return (activity.get("scenario") == "read_compact_continue"
            and activity.get("passed") is True and activity.get("client_terminal") == terminal
            and activity.get("attempts") == len(wire)
            and activity.get("operations") == [r["op"] for r in wire]
            and activity.get("transports") == [r["transport"] for r in wire]
            and activity.get("upstream_terminals") == [r["terminal"] for r in wire])


def _prewarm_ledger(row):
    """Correlate all WS turns in order to one connection and distinct settled invocations."""
    if row["target"] == "direct":
        # The direct test endpoint has no gateway account or billing ledger.
        return True
    if row["target"] != "candidate":
        return False
    gateway = [g for g in row["gateway"] if g["path"] == "/v1/responses"]
    if len(gateway) != 1 or gateway[0]["ws"] is not True or gateway[0]["prewarm_declared"] is not True:
        return False
    connection = gateway[0]["connection"]
    seen = set()
    if len(row["wire"]) != len(row["ledger"]):
        return False
    for i, (turn, entry) in enumerate(zip(row["wire"], row["ledger"])):
        request = entry["request_id"]
        cost = Decimal(entry["cost_usd"])
        if (not connection or entry["connection"] != connection or not request or request in seen
                or entry["status"] != "success" or entry["usage_source"] != "upstream"
                or entry["model"] != turn["model"] or not cost.is_finite()
                or entry["input_tokens"] != turn["input_tokens"] or entry["output_tokens"] != turn["output_tokens"]
                or (i == 0 and not cost.is_zero()) or (i > 0 and cost <= 0)):
            return False
        seen.add(request)
    return True


def _prewarm_valid(row, wire, activities):
    if len(wire) != 4 or len(activities) != 1 or not _same_activity(activities[0], wire, row["client"]):
        return False
    warm = wire[0]
    if (warm["phase"] != "prewarm" or warm["generate"] is not False or "generate" not in warm["fields"]
            or warm["prewarm_supported"] is not True or warm["store"] is not False or warm["previous"] is not None
            or warm["transport"] != "ws" or warm["op"] != "responses" or warm["terminal"] != "completed"
            or not isinstance(warm["response_id"], str) or not warm["response_id"] or row["tool_count"] != 1
            or BLOCKED_TOOLS.intersection(warm.get("tools") or []) or warm.get("results") or warm.get("compact")
            or row["target"] == "candidate" and "stream" in warm["fields"]):
        return False
    if any(type(warm[k]) is not int or warm[k] != 0
           for k in ("output_items", "input_tokens", "output_tokens", "total_tokens")):
        return False
    for turn in wire:
        if (not turn["socket_id"] or turn["socket_id"] != warm["socket_id"] or turn["model"] != warm["model"]
                or turn["input_tokens"] + turn["output_tokens"] != turn["total_tokens"]):
            return False
    return (verify_compaction_flow(row["client"], row["target"], wire[1:], warm["response_id"])
            and _prewarm_ledger(row))


def separate_generations(row):
    """Leave the original trace and comparison intact, including an unmatched prewarm."""
    activities = row["activities"]
    result = {"generation_activities": activities, "prewarms": [],
              "verified_generation_wire": row["verified_wire"]}
    if row["client"] not in WS_FLOWS:
        return result
    wire = row.get("wire", [])
    markers = [(i, turn) for i, turn in enumerate(wire)
               if turn.get("phase") == "prewarm" or turn.get("generate") is False]
    try:
        if row["client"] == WS_CONTROL:
            # The SDK exposes request_id on every received frame. Bind the
            # observed IDs to the ordered upstream trace and settlement rows.
            if (row["response_ids"] != [turn["response_id"] for turn in wire]
                    or row["request_ids"] != [entry["request_id"] for entry in row.get("ledger", [])]
                    or row["generate_false"] is not (row["target"] == "candidate")
                    or bool(markers) != row["generate_false"]):
                result["verified_generation_wire"] = False
                return result
        if not markers:
            result["verified_generation_wire"] = bool(row["verified_wire"] and
                                                      verify_compaction_flow(row["client"], row["target"], wire))
            return result
        valid = (len(markers) == 1 and markers[0][0] == 0 and _prewarm_valid(row, wire, activities))
    except (KeyError, TypeError, ValueError, InvalidOperation):
        valid = False
    result["verified_generation_wire"] = valid
    result["prewarms"] = [{"attempt": i + 1, "verified": valid, "wire": turn}
                           for i, turn in markers]
    if valid:
        activity = activities[0]
        result["generation_activities"] = [{**activity, "attempts": activity["attempts"] - 1,
                                            **{k: activity[k][1:] for k in ("operations", "transports",
                                                                            "upstream_terminals")}}]
    return result


def compare_generations(direct, observed):
    def view(row):
        split = separate_generations(row)
        return {**row, "activities": split["generation_activities"], "verified_wire": split["verified_generation_wire"]}
    return compare(view(direct), view(observed))



def compatible(results, requirements, replays, rounds):
    """A green CLI result cannot replace a failed field/event replay (or vice versa)."""
    passed = []
    for client, required in requirements.items():
        if not required or not all(replays.get(name) == "PASS" for name in required):
            continue
        rows = [r for r in results if r["client"] == client and r["target"] in ("direct", "candidate")]
        grouped = {(r["target"], r["round"]): r for r in rows}
        if len(rows) != 2 * rounds or len(grouped) != len(rows) or not all(r["passed"] for r in rows):
            continue
        for iteration in range(1, rounds + 1):
            direct, candidate = (grouped.get((target, iteration)) for target in ("direct", "candidate"))
            if not direct or not candidate or not compare_generations(direct, candidate)["matches"]:
                break
        else:
            passed.append(client)
    return passed
