"""Collect or verify the two additional E05 host input probes, outside the main matrix."""
import argparse
import json
import os
from pathlib import Path
import subprocess
import sys

import join
import record


def collect(candidate):
    host = join.module("host")
    env = host.local_env()
    join.require(env.get("LAIAI_TEST_CADDY") == "1", "encoding evidence requires Caddy")

    def check(*args):
        return subprocess.check_output(args, cwd=host.ROOT, env=env, text=True).strip()

    def check_revision():
        join.require(check("git", "rev-parse", "HEAD") == candidate
                     and not check("git", "status", "--porcelain", "--untracked-files=all"),
                     "wrong or dirty host encoding candidate")

    check_revision()
    tools = dict(go=check("go", "version"), caddy=check("caddy", "version"))
    result = subprocess.run(join.ENCODING_COMMAND, cwd=host.ROOT, env=env, check=True, capture_output=True)
    check_revision()
    events = record.retain((join.decode(line) for line in result.stdout.splitlines()), join.ENCODING_MARKER)
    raw = "".join(json.dumps(event) + "\n" for event in events).encode()
    return join.encoding_files(raw, candidate, tools)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--candidate", required=True, help="expected full LAIAI commit")
    parser.add_argument("--verify", action="store_true", help="offline replay only")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        if not args.verify:
            join.require(not args.out.exists(), "new capture requires a new directory")
            join.export(args.out, collect(args.candidate), False)
        join.verify_encodings(args.out, args.candidate)
    except (OSError, ValueError, KeyError, TypeError, AttributeError, subprocess.CalledProcessError) as exc:
        sys.exit(f"E05 补充编码拒判，{exc}")
    print("E05 两种补充编码复核通过，Gin 和 Caddy 共 18 条观察。")
