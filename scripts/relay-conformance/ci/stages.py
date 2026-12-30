"""Read-only verification for local branches and their open relay PRs."""

import argparse
import json
import os
import re
import subprocess
import sys

REPO = "CZ3700/LAIAI-API"
WORKFLOW = ".github/workflows/ci.yml"
JOBS = {"gate", "go", "pg-migrate", "redline-and-infra", "web-react"}


class Incomplete(ValueError):
    """The available evidence cannot certify this exact PR checkout."""


def require(condition, message):
    if not condition:
        raise Incomplete(message)


def read(*args):
    try:
        result = subprocess.run(
            args, text=True, capture_output=True, check=True, timeout=45,
            env=dict(os.environ, GH_PROMPT_DISABLED="1", GIT_TERMINAL_PROMPT="0"),
        )
    except (OSError, subprocess.SubprocessError) as error:
        # Raw output or a command line can contain local paths or remotes.
        raise Incomplete(f"{args[0]} 读取失败，请检查连接、权限和本地分支") from error
    return result.stdout.strip()


def api(path):
    return json.loads(read("gh", "api", "--hostname", "github.com",
                           "--method", "GET", f"repos/{REPO}/{path}"))


def complete_page(data, key):
    rows = data[key]
    require(isinstance(rows, list) and rows and len(rows) == data["total_count"], "记录缺失或响应不完整")
    return rows


def branch(side, *, base=False):
    require(side["repo"]["full_name"] == REPO, "分支不在指定仓库内")
    ref, sha = side["ref"], side["sha"]
    require((base and ref == "main") or re.fullmatch(r"codex/relay-[a-z0-9-]+", ref),
            "不是本仓库的中转阶段分支")
    require(re.fullmatch("[0-9a-f]{40}", sha), "无效的提交号")
    return ref, sha


def verify_refs(base, head):
    origin = read("git", "remote", "get-url", "origin").removesuffix(".git")
    require(origin in (f"https://github.com/{REPO}", f"git@github.com:{REPO}",
                       f"ssh://git@github.com/{REPO}"), "origin 未指向本仓库")
    # Read local branch tips directly. A remote-tracking branch may be stale.
    wanted = {f"refs/heads/{ref}": sha for ref, sha in (base, head)}
    for ref, sha in wanted.items():
        require(read("git", "rev-parse", "--verify", ref) == sha,
                f"本地 {ref} 与 PR 版本不一致")
    # Include staged edits, unstaged edits and untracked source in linked
    # worktrees. An unrelated active branch need not be clean.
    for entry in read("git", "worktree", "list", "--porcelain", "-z").split("\0\0"):
        if not entry:
            continue
        fields = dict(item.split(" ", 1) for item in entry.split("\0") if " " in item)
        ref = fields.get("branch")
        if ref in wanted:
            require(fields["HEAD"] == wanted[ref], f"{ref} 工作树版本已变化")
            dirty = read("git", "--no-optional-locks", "-C", fields["worktree"], "status",
                         "--porcelain", "--untracked-files=normal")
            require(not dirty, f"{ref} 工作树仍有未提交或未跟踪的改动")
    rows = read("git", "ls-remote", "--heads", "origin", *wanted).splitlines()
    actual = {ref: sha for sha, ref in (row.split() for row in rows)}
    require(len(rows) == len(wanted) and actual == wanted, "远端或目标分支已变化")


def verify_run(number, base, head, run):
    require(run["repository"]["full_name"] == run["head_repository"]["full_name"] == REPO
            and run["event"] == "pull_request" and run["path"] == WORKFLOW
            and (run["head_branch"], run["head_sha"]) == head, "检查来源或提交不符")
    links = [p for p in run["pull_requests"] if p["number"] == number]
    require(len(links) == 1, "CI 没有关联当前 PR")
    for key, expected in (("base", base), ("head", head)):
        side = links[0][key]
        require((side["ref"], side["sha"]) == expected, "CI 对应的来源或目标版本已变化")
    rid, attempt = run["id"], run["run_attempt"]
    require(all(type(n) is int and n > 0 for n in (rid, attempt)), "运行标识无效")
    require(run["status"] == "completed" and run["conclusion"] == "success",
            f"运行 {rid} 第 {attempt} 次尚未成功")
    return rid, attempt


def verify_jobs(run_id, attempt, sha, jobs):
    names = [j["name"] for j in jobs]
    require(len(set(names)) == len(names) and JOBS.issubset(names),
            "本次运行的五个必要任务不完整或重名")
    for job in jobs:
        require((job["run_id"], job["run_attempt"], job["head_sha"]) == (run_id, attempt, sha),
                "任务属于其他运行、重跑次数或提交")
        require(job["status"] == "completed" and job["conclusion"] == "success",
                "存在未完成、跳过或失败的任务")


def check(number):
    pr = api(f"pulls/{number}")
    require(pr["number"] == number and pr["state"] == "open", "需要当前打开的 PR")
    base = branch(pr["base"], base=True)
    head = branch(pr["head"])
    require(head[0] != base[0], "来源与目标分支相同")
    runs = complete_page(api("actions/workflows/ci.yml/runs?"
                             f"event=pull_request&head_sha={head[1]}&per_page=100"),
                         "workflow_runs")
    # Never select an older successful check when the newest one is pending.
    latest = max(runs, key=lambda r: r["id"])
    rid, attempt = verify_run(number, base, head, latest)
    jobs = complete_page(api(f"actions/runs/{rid}/attempts/{attempt}/jobs?per_page=100"), "jobs")
    verify_jobs(rid, attempt, head[1], jobs)
    verify_refs(base, head)
    docs = read("git", "diff", "--name-only", "--no-renames", "--diff-filter=AM",
                f"{base[1]}...{head[1]}", "--", "docs/relay-kernel/")
    return {
        "pr": number, "draft": pr["draft"], "head": head[0], "sha": head[1],
        "base": base[0], "base_sha": base[1], "ci": rid, "attempt": attempt,
        "passed_jobs": len(jobs), "relay_docs_changed": bool(docs),
    }


def main(argv=None):
    parser = argparse.ArgumentParser(description="核对本地分支、远端 PR 和对应版本的 GitHub CI")
    parser.add_argument("pr", nargs="+", type=int, help="要核对的中转 PR 编号")
    numbers = parser.parse_args(argv).pr
    if any(n <= 0 for n in numbers):
        parser.error("PR 编号必须为正数")
    valid = True
    for number in dict.fromkeys(numbers):
        try:
            row = check(number)
        except (KeyError, TypeError, ValueError, AttributeError) as error:
            valid = False
            reason = str(error) if isinstance(error, Incomplete) else "返回数据不完整"
            print(f"#{number} 未核实，{reason}", file=sys.stderr)
        else:
            print(json.dumps(row, ensure_ascii=False, sort_keys=True))
    return 0 if valid else 1


if __name__ == "__main__":
    sys.exit(main())
