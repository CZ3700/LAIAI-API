import copy
from pathlib import Path
import tempfile
import unittest

import rollout


class TestRollout(unittest.TestCase):
    def setUp(self):
        self.people = {"pilot": 101, "pool": list(range(1, 101))}

    def test_plan_is_repeatable_and_nested(self):
        ranks = rollout.rank(self.people)
        self.assertEqual(len(set(ranks)), 100)
        self.assertEqual(ranks, rollout.rank({"pilot": 101, "pool": list(range(100, 0, -1))}))
        plan = rollout.plan("full", self.people)
        self.assertEqual([len(p["enabled"]) for p in plan], [1, 1, 5, 25, 0, 25, 100, 0])
        self.assertEqual(plan[3]["enabled"], plan[5]["enabled"])
        self.assertEqual(sum(p["duration"] for p in plan), 7 * 1800)
        self.assertEqual([len(p["work"]) for p in plan], [600] * 7 + [10])
        self.assertEqual(
            [sum(i in p["enabled"] for i in p["work"]) for p in plan], [600, 6, 30, 150, 0, 150, 600, 0]
        )
        for p in plan[1:-1]:
            self.assertTrue(all(p["work"].count(i) == 6 for i in ranks))
            self.assertIn(ranks[0], p["work"][-10:])
        with self.assertRaises(ValueError):
            rollout.rank(dict(self.people, pilot=1))

    def test_no_compression_of_elapsed_time(self):
        plan = rollout.plan("full", self.people)
        events = [
            dict(
                phase=p["phase"],
                enabled=p["enabled"],
                start=n * 1800000,
                finish=n * 1800000 + p["duration"] * 1000,
            )
            for n, p in enumerate(plan)
        ]
        rollout.windows(plan, events)
        for field, value in (("enabled", []), ("start", 0), ("finish", 1800001)):
            rows = copy.deepcopy(events)
            rows[1][field] = value
            with self.assertRaises(ValueError):
                rollout.windows(plan, rows)
        with self.assertRaises(ValueError):
            rollout.windows(rollout.plan("smoke", self.people), events)

    def test_duplicate_or_crossed_association(self):
        rows = [{"id": "one"}, {"id": "two"}]
        self.assertEqual(len(rollout.index(rows, "id")), 2)
        with self.assertRaises(ValueError):
            rollout.index(rows + rows, "id")
        a = dict(
            request_id="rid",
            org_id=1,
            attempt=1,
            operation="task_create",
            terminal="completed",
            delivery="available",
            stream=False,
        )
        rollout.attempt(a, "rid", 1)
        for field, value in (
            ("org_id", True),
            ("request_id", "other"),
            ("operation", "chat"),
            ("attempt", 2),
            ("delivery", "unknown"),
            ("terminal", "failed"),
            ("stream", 1),
        ):
            with self.assertRaises(ValueError):
                rollout.attempt(dict(a, **{field: value}), "rid", 1)

    def test_schedule_time_and_owner(self):
        ranks = rollout.rank(self.people)
        self.assertEqual(rollout.offset(0), 0)
        self.assertEqual(rollout.offset(1), 12)
        self.assertEqual(rollout.offset(59), 1752)
        p = rollout.plan("smoke", self.people)[2]
        self.assertEqual(len(p["work"]), 10)
        self.assertEqual(sum(i in ranks[:5] for i in p["work"]), 3)

    def test_no_boolean_in_integer_fields(self):
        with self.assertRaises(ValueError):
            rollout.rank(dict(self.people, pool=[True] + list(range(2, 101))))
        with self.assertRaises(ValueError):
            rollout.equal({"n": 1}, {"n": True}, "bad numeric coercion")
        with self.assertRaises(ValueError):
            rollout.parse('{"stage":"x","stage":"y"}')

    def test_all_four_views_required(self):
        # Small in-memory controls for the verifier. The runner never imports these.
        plan = rollout.plan("smoke", self.people)
        stages, client, suppliers, tasks, attempts = [], [], [], [], []
        for n, p in enumerate(plan):
            start = n * 100
            stages.append(dict(phase=p["phase"], enabled=p["enabled"], start=start, finish=start + 90))
            for org in p["work"]:
                seq = len(client) + 1
                tag = f"item-{seq:05d}"
                req, task = f"req-{seq}", f"tsk_{seq}"
                modern = org in p["enabled"]
                client.append(
                    dict(
                        seq=seq,
                        org=org,
                        request=req,
                        phase=p["phase"],
                        task=task,
                        start=start + 1,
                        finish=min(n + 1, 7) * 100 + 50,
                        replay=int(modern),
                        deny=int(not modern),
                        cross=404,
                        body=rollout.digest(("test-asset/" + tag + "\n").encode() * 32),
                        channel="managed" if modern else "direct",
                    )
                )
                suppliers.append(dict(tag=tag, creates=1, polls=1, files=1, remote="remote-" + tag))
                tasks.append(
                    dict(
                        task=task,
                        org=org,
                        remote="remote-" + tag,
                        version=1 + int(modern),
                        captured=True,
                        logged=True,
                        stored_attempts=int(modern),
                        terminal=True,
                        artifact=int(modern),
                        request=req if modern else "",
                    )
                )
                if modern:
                    attempts.append(
                        dict(
                            request_id=req,
                            org_id=org,
                            attempt=1,
                            operation="task_create",
                            terminal="completed",
                            delivery="available",
                            stream=False,
                        )
                    )
        total = len(client)
        drain = dict(
            tasks=total,
            runs=len(attempts),
            holds=total,
            captures=total,
            logs=total,
            active=0,
            bad=0,
            leases=0,
            artifacts=len(attempts),
            steps=len(attempts),
        )
        with tempfile.TemporaryDirectory() as d:
            out = Path(d)
            (out / "roster.json").write_text(rollout.canon(self.people))
            (out / "drain.json").write_text(rollout.canon(drain))

            def save(k, rows):
                (out / (k + ".jsonl")).write_text("".join(rollout.canon(row) + "\n" for row in rows))

            views = dict(stages=stages, upstream=suppliers, attempts=attempts, tasks=tasks, client=client)
            for name, rows in views.items():
                save(name, rows)
            alerts = out / "unexpected.json"
            with self.assertRaises(FileNotFoundError):
                rollout.audit(out, "smoke")
            for count, samples in ((1, []), (0, [{}]), (False, [])):
                alerts.write_text(rollout.canon(dict(count=count, samples=samples)))
                with self.assertRaises(ValueError):
                    rollout.audit(out, "smoke")
            alerts.write_text(rollout.canon(dict(count=0, samples=[])))
            self.assertEqual(rollout.audit(out, "smoke")["tasks"], 80)
            for name, change in (
                ("upstream", dict(creates=2)),
                ("attempts", dict(request_id="wrong")),
                ("tasks", dict(captured=False)),
                ("client", dict(finish=50)),
                ("client", dict(body="wrong")),
                ("client", dict(cross=200)),
            ):
                rows = views[name]
                save(name, [dict(rows[0], **change), *rows[1:]])
                with self.assertRaises((ValueError, KeyError)):
                    rollout.audit(out, "smoke")
                save(name, rows)
            (out / "drain.json").write_text(rollout.canon(dict(drain, leases=1)))
            with self.assertRaises(ValueError):
                rollout.audit(out, "smoke")
