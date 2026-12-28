"""Recompute client delivery, routing, authority, and durable task results."""

import evidence as ev
import probe
import video_capture as vc
import video_wire as wire
import workload as w

PRODUCTS = ("new_api", "laiai")
CLIENT = set(probe.project("video.ok", 0, {}, b"")[0]) | {"redirect", "exposed", "pending"}
TASK = {"id", "remote", "phase", "state", "owner", "driver", "version", "events", "artifacts", "downloaded"}
EVENT = {"role", "method", "job", "http", "accepted", "matches", "reply", "size"}


def check_settings(name, product, settings):
    p = wire.PROFILES[name]
    reference = product == "new_api"
    driver = name if reference else p.provider
    w.require(
        product in PRODUCTS
        and settings.get("profile") == "video_" + name
        and settings.get("driver") == settings.get("channel_type") == driver
        and settings.get("code") == p.code
        and settings.get("model") == p.model
        and settings.get("workflow") == (0 if reference else 2)
        and type(settings["max_sends"]) is int
        and settings["max_sends"] > 0
        and settings["redis"] is True,
        "wrong configured channel",
    )
    if reference:
        w.require(
            settings.get("monitor") is True
            and settings.get("disk_limit") == 95
            and type(settings.get("disk_pct")) in (int, float)
            and 0 <= settings["disk_pct"] <= 100,
            "no native availability sample",
        )


def registered(name, case, rows):
    w.require([row["step"] for row in rows] == vc.steps(case), "missing or unregistered video step")
    for row in rows:
        step = row["step"]
        w.require(
            set(row) == ev.FIELDS
            and row["step_sha"] == vc.step_hash(name, case, step)
            and isinstance(row["origin"], list),
            "changed video request",
        )
        for e in row["origin"]:
            w.require(
                set(e) == EVENT
                and type(e["accepted"]) is bool
                and type(e["matches"]) is bool
                and type(e["http"]) is int
                and ev.DIGEST.fullmatch(e["reply"])
                and ev.DIGEST.fullmatch(e["job"]),
                "invalid origin event",
            )
        client, gw = row["client"], row["gateway"]
        w.require(
            set(gw) == {"ingress", "attempts", "tasks", "overloaded", "writes"}
            and type(gw["writes"]) is int
            and gw["writes"] >= 0
            and (gw["overloaded"] is None or type(gw["overloaded"]) is bool)
            and all(isinstance(gw[k], list) for k in ("ingress", "attempts", "tasks")),
            "missing gateway observation",
        )
        w.require(
            len(gw["ingress"]) == int(client is not None)
            and (step != "poll" or client is None)
            and (step != "submit" or client is not None),
            "missing video ingress",
        )
        if client is not None:
            w.require(
                set(client) == CLIENT
                and type(client["http"]) is int
                and type(client["size"]) is int
                and ev.DIGEST.fullmatch(client["sha"])
                and (not client["id"] or ev.DIGEST.fullmatch(client["id"]))
                and all(
                    type(client[k]) is bool
                    for k in ("error", "model_ok", "exposed", "redirect", "has_data", "pending")
                ),
                "missing response observation",
            )
        for task in gw["tasks"]:
            w.require(
                set(task) == TASK
                and ev.DIGEST.fullmatch(task["id"])
                and (not task["remote"] or ev.DIGEST.fullmatch(task["remote"]))
                and type(task["owner"]) is bool
                and type(task["driver"]) is bool
                and type(task["version"]) is int,
                "incorrect task projection",
            )
        w.require(len({t["id"] for t in gw["tasks"]}) == len(gw["tasks"]), "duplicate tasks")


def expected_calls(case, step, direct, count):
    if case not in direct:
        return []
    calls = direct[case]
    if step == "submit":
        return calls[:1]
    if step == "poll":
        return [event for event in calls if event["role"] in ("poll", "resolve")]
    if step in ("file", "head") and calls[-1]["role"] == "file":
        if case == "expired" and step == "file" and count > 1:
            # One re-resolution through the exact same job, never another create.
            if count == 3 and calls[-2]["role"] == "resolve":
                # A previously bound file_id is a valid refresh key. Match
                # that exact file and its response, not an arbitrary GET.
                return calls[-1:] + calls[-2:]
            return calls[-1:] + calls[1:]
        return calls[-1:]
    return []


def trace(step, row, primary, expected, issues, missing):
    client, gw, origin = row["client"], row["gateway"], row["origin"]
    if gw["overloaded"]:
        missing.add("system_overload")
    if client:
        op, _ = probe.operation(
            "POST" if step == "submit" else "HEAD" if step == "head" else "GET",
            "/v1/videos"
            if step == "submit"
            else "/v1/videos/id" + ("/content" if step == "head" or step.endswith("file") else ""),
        )
        seen = gw["ingress"][0]
        if seen["op"] != op or seen["parent"] != ("" if step == "submit" else primary):
            issues.add(step + "_binding")
        if not ev.DIGEST.fullmatch(seen["request"]):
            missing.add("request_id")
        if client["exposed"] or client["redirect"]:
            issues.add(step + "_unsafe_output")
    if step == "head" and len(origin) == 1 and origin[0]["method"] == "HEAD":
        expected = [dict(e, method="HEAD") for e in expected]
    if origin != expected:
        issues.add(step + "_upstream")
    attempts = [x["http"] for x in gw["attempts"]]
    if step in ("head", "file") and len(attempts) != len(origin):
        # A separately constructed downloader is visible in the ingress write
        # trace only. Poll and resolve must still appear on the traced client.
        if gw["writes"] != len(origin):
            missing.add("file_trace")
        origin = [e for e in origin if e["role"] != "file"]
    if attempts != [x["http"] for x in origin]:
        missing.add("attempt_trace")


def delivery(case, rows, media, issues):
    final = rows["read"]["client"] or {}
    first = rows["submit"]["client"]
    if (
        first["http"] not in (200, 201, 202)
        or first["state"] not in ("queued", "running")
        or not first["model_ok"]
        or first["error"]
        or not first["id"]
    ):
        issues.add("receipt")
    terminal = "failed" if case == "failed" else "completed"
    if (
        final.get("id") != first["id"]
        or final.get("http") != 200
        or not final.get("model_ok")
        or final.get("state") != terminal
        or (final.get("error") and case != "failed")
    ):
        issues.add("client_state")
    reply = rows["file"]["client"]
    if case in ("failed", "expired"):
        if not ev.explicit_error(reply, {400, 403, 404, 409, 410, 422, 502}):
            issues.add("failure_delivery")
    elif not ev.valid_download(reply, "file", media):
        issues.add("file_bytes")
    if case == "json":
        if not ev.valid_download(rows["head"]["client"], "head", media):
            issues.add("head_metadata")
        for step in ("anon_read", "anon_file", "denied_read", "denied_file"):
            if not ev.explicit_error(rows[step]["client"], {401, 403, 404}):
                issues.add(step + "_authority")


def binding(name, product, case, wire_id):
    job = vc.job_id(name, case)
    w.require(probe.task_hash(job) == wire_id, "wrong direct identifier")
    if product == "laiai":
        if name == "kling":
            return probe.task_hash("text2video:" + job)
        if name == "jimeng":
            return probe.task_hash(wire.PROFILES[name].model + ":" + job)
    return wire_id


def durable(case, rows, saved, remote, media, product, issues):
    public = rows["submit"]["client"]["id"]
    if not public or set(saved) != {public} or public == remote:
        issues.add("local_receipt")
    for step, row in rows.items():
        view = next((t for t in row["gateway"]["tasks"] if t["id"] == public), {})
        if (
            not view.get("owner")
            or not view.get("driver")
            or view.get("remote") != remote
            or view.get("version") != (2 if product == "laiai" else 0)
        ):
            issues.add("persistent_binding")
        if step == "submit":
            if view.get("state") not in ("queued", "running"):
                issues.add("initial_state")
        elif view.get("state") != ("failed" if case == "failed" else "completed"):
            issues.add("terminal_state")
        if product == "laiai":
            expected_bytes = media["size"] if step == "file" and case in ("json", "multipart") else 0
            if view.get("downloaded") != expected_bytes:
                issues.add("download_evidence")
            if view.get("events") != int(step != "submit"):
                issues.add("terminal_events")
            if step != "submit" and case != "failed" and not view.get("artifacts"):
                issues.add("no_artifact")


def judge(name, product, case, observations, direct, media, previous):
    registered(name, case, observations)
    rows = {r["step"]: r for r in observations}
    first = rows["submit"]["client"]
    issues, missing = set(), set()
    calls = [x for row in observations for x in row["origin"]]
    sends = [x for x in calls if x["role"] == "submit"]
    for step, row in rows.items():
        expected = expected_calls(case, step, direct, len(row["origin"]))
        trace(step, row, first["id"], expected, issues, missing)
        now = {t["id"]: t for t in row["gateway"]["tasks"]}
        if not previous <= now.keys():
            missing.add("lost_task_history")
    saved = {k: t for k, t in now.items() if k not in previous}
    if len(sends) > 1:
        issues.add("duplicate_create")
    if case in ("unauthorized", "unsupported"):
        expected = {401, 403} if case == "unauthorized" else {400, 403, 404, 422, 503}
        if calls or saved or not ev.explicit_error(first, expected):
            issues.add("admission")
    elif case == "rejected":
        if not ev.explicit_error(first, {400, 422}) or any(t["state"] != "failed" for t in saved.values()):
            issues.add("rejection")
    elif case == "lost":
        view = saved.get(first["id"], {})
        if (
            len(saved) != 1
            or not first["id"]
            or not first["model_ok"]
            or not view.get("owner")
            or not view.get("driver")
            or view.get("state") != "queued"
            or view.get("remote")
            or view.get("phase") != "confirming"
            or first["phase"] != "confirming"
            or first["http"] != 202
            or not first["pending"]
            or first["state"] != "queued"
            or view.get("version") != (2 if product == "laiai" else 0)
            or view.get("events")
            or view.get("artifacts")
            or view.get("downloaded")
            or first["error"]
        ):
            issues.add("unconfirmed_acceptance")
    else:
        delivery(case, rows, media, issues)
        wire_id = direct[case][0]["job"]
        if first["id"] == wire_id:
            issues.add("local_receipt")
        durable(case, rows, saved, binding(name, product, case, wire_id), media, product, issues)
    result = "unconfirmed" if case == "lost" else "met"
    if missing:
        result = "unverified"
    elif issues:
        result = "difference"
    return dict(
        case=case,
        result=result,
        issues=sorted(issues),
        missing=sorted(missing),
        http=[r["client"]["http"] if r["client"] else None for r in observations],
        creates=len(sends),
        file_reads=sum(x["role"] == "file" for x in calls),
        refresh=[x["role"] for x in rows.get("file", {}).get("origin", []) if x["role"] != "file"],
        accepted=sum(x["accepted"] for x in sends),
        tasks=len(saved),
    )
