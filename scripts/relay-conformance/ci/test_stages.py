import contextlib
import io
import json
import subprocess
import unittest
from unittest import mock

import stages


class StageTest(unittest.TestCase):
    def setUp(self):
        self.head = ("codex/relay-example", "a" * 40)
        self.base = ("codex/relay-parent", "b" * 40)
        repo = {"full_name": stages.REPO}
        link = {"number": 7}
        self.pr = {"state": "open", "number": 7, "draft": True}
        self.refs = {}
        for key, (ref, sha) in (("head", self.head), ("base", self.base)):
            link[key] = {"ref": ref, "sha": sha}
            self.pr[key] = dict(link[key], repo=repo)
            self.refs[f"refs/heads/{ref}"] = sha
        self.run = dict(
            head_repository=repo, repository=repo, head_branch=self.head[0],
            head_sha=self.head[1], id=71, run_attempt=2, path=stages.WORKFLOW,
            event="pull_request", status="completed", conclusion="success",
            pull_requests=[link],
        )
        self.jobs = [
            dict(run_id=71, run_attempt=2, head_sha=self.head[1], name=name,
                 status="completed", conclusion="success")
            for name in ("gate", "go", "pg-migrate", "redline-and-infra", "web-react")
        ]
        self.runs = {"total_count": 1, "workflow_runs": [self.run]}
        self.job_page = {"total_count": 5, "jobs": self.jobs}
        self.remote = dict(self.refs)
        self.dirty = ""
        self.docs = "docs/relay-kernel/notes.md"
        self.origin = f"git@github.com:{stages.REPO}.git"
        self.requests = {
            "pulls/7": self.pr,
            f"actions/workflows/ci.yml/runs?event=pull_request&head_sha={self.head[1]}&per_page=100": self.runs,
            "actions/runs/71/attempts/2/jobs?per_page=100": self.job_page,
        }
        patch = mock.patch.object(stages, "read", side_effect=self.respond)
        self.addCleanup(patch.stop)
        self.read = patch.start()

    def respond(self, *cmd):
        if cmd[0] == "gh":
            self.assertEqual(cmd[:-1], ("gh", "api", "--hostname", "github.com", "--method", "GET"))
            prefix = f"repos/{stages.REPO}/"
            self.assertTrue(cmd[-1].startswith(prefix))
            key = cmd[-1].removeprefix(prefix)
            self.assertIn(key, self.requests)
            return json.dumps(self.requests[key])
        self.assertEqual(cmd[0], "git")
        if cmd[1:] == ("remote", "get-url", "origin"):
            return self.origin
        if cmd[1:3] == ("rev-parse", "--verify"):
            return self.refs[cmd[3]]
        if cmd[1:3] == ("worktree", "list"):
            return "".join(f"worktree /temporary/tree {n}\0HEAD {sha}\0branch {ref}\0\0"
                           for n, (ref, sha) in enumerate(self.refs.items()))
        if cmd[1] == "--no-optional-locks":
            self.assertEqual(cmd[2], "-C")
            self.assertIn(cmd[3], ("/temporary/tree 0", "/temporary/tree 1"))
            self.assertEqual(cmd[4:], ("status", "--porcelain", "--untracked-files=normal"))
            return self.dirty
        if cmd[1:4] == ("ls-remote", "--heads", "origin"):
            self.assertEqual(set(cmd[4:]), set(self.refs))
            return "\n".join(f"{sha}\t{ref}" for ref, sha in self.remote.items())
        if cmd[1] == "diff":
            self.assertIn(f"{self.base[1]}...{self.head[1]}", cmd)
            return self.docs
        self.fail("unexpected command")

    def rejected(self):
        with self.assertRaises(stages.Incomplete):
            stages.check(7)

    def test_complete_draft_is_not_approval(self):
        row = stages.check(7)
        self.assertEqual((row["passed_jobs"], row["attempt"], row["draft"]), (5, 2, True))
        self.assertTrue(row["relay_docs_changed"])
        self.assertEqual(row["base_sha"], self.base[1])

    def test_main_target_and_missing_docs(self):
        self.pr["base"]["ref"] = self.run["pull_requests"][0]["base"]["ref"] = "main"
        for refs in (self.refs, self.remote):
            refs["refs/heads/main"] = refs.pop("refs/heads/" + self.base[0])
        self.docs = ""
        self.assertFalse(stages.check(7)["relay_docs_changed"])

    def test_local_or_remote_drift(self):
        for refs in (self.refs, self.remote):
            for name, sha in refs.items():
                with self.subTest(name=name):
                    refs[name] = "c" * 40
                    self.rejected()
                    refs[name] = sha

    def test_uncommitted_edits_prevent_a_clean_receipt(self):
        for state in (" M changed.go", "A  staged.go", "?? new.go"):
            self.dirty = state
            self.rejected()

    def test_wrong_origin(self):
        self.origin = "https://github.com/another/project"
        self.rejected()

    def test_unrelated_pr_or_fork(self):
        self.pr["state"] = "closed"
        self.rejected()
        self.pr.update(state="open", number=8)
        self.rejected()
        self.pr["number"] = 7
        self.pr["head"]["repo"] = {"full_name": "another/project"}
        self.rejected()

    def test_wrong_pr_link(self):
        self.run["pull_requests"][0]["number"] = 8
        self.rejected()
        self.run["pull_requests"] = []
        self.rejected()

    def test_old_base_or_head(self):
        for key in ("base", "head"):
            side = self.run["pull_requests"][0][key]
            for field in ("ref", "sha"):
                original = side[field]
                side[field] = "wrong"
                self.rejected()
                side[field] = original

    def test_wrong_workflow_or_event(self):
        for field in ("event", "path", "head_branch", "head_sha", "status", "conclusion"):
            previous = self.run[field]
            self.run[field] = "other"
            self.rejected()
            self.run[field] = previous

    def test_newer_unfinished_run_blocks_old_green(self):
        self.runs["total_count"] = 2
        self.runs["workflow_runs"].append(dict(self.run, id=75, status="queued", conclusion=None))
        self.rejected()
        self.runs["workflow_runs"].reverse()
        self.rejected()

    def test_incomplete_pages(self):
        for page in (self.runs, self.job_page):
            page["total_count"] += 1
            self.rejected()
            page["total_count"] -= 1

    def test_missing_or_duplicate_jobs(self):
        self.jobs[0]["name"] = "other"
        self.rejected()
        self.jobs[0]["name"] = "gate"
        self.jobs.append(self.jobs[1])
        self.job_page["total_count"] += 1
        self.rejected()

    def test_skip_cancel_failure_and_mixed_attempts(self):
        for field, value in (("conclusion", "skipped"), ("conclusion", "failure"),
                             ("conclusion", "cancelled"), ("status", "in_progress"),
                             ("run_id", 72), ("run_attempt", 1), ("head_sha", "c" * 40)):
            with self.subTest(field=field, value=value):
                job = self.jobs[2]
                previous = job[field]
                job[field] = value
                self.rejected()
                job[field] = previous

    def test_multiple_prs_retain_error_and_do_not_dump_input(self):
        self.requests["pulls/8"] = {"private": "not-for-the-log"}
        stdout, stderr = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            self.assertEqual(stages.main(["8", "7", "7"]), 1)
        self.assertIn("#8", stderr.getvalue())
        self.assertNotIn("not-for-the-log", stderr.getvalue())
        self.assertEqual(json.loads(stdout.getvalue())["pr"], 7)


class ReadTest(unittest.TestCase):
    def test_failure_does_not_echo_command_or_diagnostics(self):
        failure = subprocess.CalledProcessError(1, "hidden-command", stderr="hidden-diagnostic")
        with mock.patch("subprocess.run", side_effect=failure):
            with self.assertRaises(stages.Incomplete) as result:
                stages.read("git", "hidden-argument")
        self.assertNotIn("hidden", str(result.exception))


if __name__ == "__main__":
    unittest.main()
