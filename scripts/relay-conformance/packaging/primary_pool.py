"""Check a single PostgreSQL 16 primary budget. No database or Docker access."""

import argparse
import json
from pathlib import Path
import sys


SERVICES = {"all": "core", "gateway": "core", "admin": "core-admin", "worker": "core-worker"}
SERVER = {"max_connections", "superuser_reserved_connections", "reserved_connections"}


def parse(text):
    def unique(pairs):
        values = dict(pairs)
        if len(values) != len(pairs):
            raise ValueError("duplicate field")
        return values

    return json.loads(text, object_pairs_hook=unique)


def fields(obj, required, name):
    if not isinstance(obj, dict) or obj.keys() != required:
        raise ValueError(f"{name} needs exactly these fields: {', '.join(sorted(required))}")


def integer(value, name, minimum=0):
    if type(value) is not int or not minimum <= value <= 2**31 - 1:
        raise ValueError(f"{name} must be an integer in [{minimum}, 2147483647]")
    return value


def evaluate(plan):
    fields(plan, {"server", "pools", "other", "margin"}, "plan")
    server = plan["server"]
    fields(server, SERVER, "server")
    limit = integer(server["max_connections"], "max_connections", 1)
    protected = sum(integer(server[key], key) for key in SERVER - {"max_connections"})
    available = limit - protected - integer(plan["other"], "other") - integer(plan["margin"], "margin", 1)
    pools = plan["pools"]
    if not isinstance(pools, dict) or pools.keys() not in ({"all"}, {"gateway", "admin", "worker"}):
        raise ValueError("use all alone, or gateway, admin and worker together")

    planned = idle = completion = 0
    services = {}
    for role, pool in pools.items():
        fields(pool, {"peak", "open", "idle", "completion_reserve"}, role)
        peak = integer(pool["peak"], f"{role}.peak", 1)
        opened = integer(pool["open"], f"{role}.open", 1)
        kept = integer(pool["idle"], f"{role}.idle")
        if kept > opened:
            raise ValueError(f"{role}.idle exceeds open")
        reserve = pool["completion_reserve"]
        if type(reserve) is not bool:
            raise ValueError(f"{role}.completion_reserve must be a boolean")
        if reserve and (role not in ("gateway", "all") or opened < 4):
            raise ValueError("completion reserve requires a gateway with at least four connections")

        # Idle slots and the single reserved connection are inside MaxOpenConns.
        planned += peak * opened
        idle += peak * kept
        completion += peak * int(reserve)
        services[SERVICES[role]] = {"environment": {
            "LAIAI_DB_MAX_OPEN_CONNS": str(opened),
            "LAIAI_DB_MAX_IDLE_CONNS": str(kept),
            "LAIAI_DB_COMPLETION_RESERVE": "1" if reserve else "0",
        }}

    if planned > available:
        raise ValueError(f"planned primary connections ({planned}) exceed available slots ({available})")
    counts = dict(available=available, planned=planned, idle=idle,
                  completion=completion, remaining=available - planned)
    return counts, {"services": services}


def main(argv):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--write", type=Path, help="exclusively create a new Compose overlay after validation")
    args = parser.parse_args(argv)
    counts, overlay = evaluate(parse(sys.stdin.read()))
    if args.write is not None:
        with args.write.open("x", encoding="utf-8") as output:
            json.dump(overlay, output, indent=2)
            output.write("\n")
    print(json.dumps(counts, sort_keys=True))


if __name__ == "__main__":
    try:
        main(sys.argv[1:])
    except (OSError, ValueError) as exc:
        sys.exit(str(exc))
