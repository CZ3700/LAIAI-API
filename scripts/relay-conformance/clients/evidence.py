"""Pure gates used by the isolated client runner and offline regression tests."""
from collections import Counter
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
            if not direct or not candidate or not compare(direct, candidate)["matches"]:
                break
        else:
            passed.append(client)
    return passed
