"""Semantic checks. A complete capture may contain any number of product differences."""
from collections import Counter
import re

import probe
import workload as w

ARMS = ("default.laiai", "default.new_api", "configured.new_api", "configured.laiai")
DIGEST = re.compile(r"[0-9a-f]{64}")
FIELDS = {"step", "step_sha", "client", "origin", "gateway"}


def expected_op(case, step):
    if step in ("submit", "repeat", "conflict"):
        return case.split(".")[0]
    if step in ("remix", "head"):
        return step
    return "file" if step in w.READS else "poll"


def registered(case, rows, direct):
    w.require([r["step"] for r in rows] == probe.steps(case, direct), case + ": missing or extra step")
    for row in rows:
        step = row["step"]
        w.require(set(row) == FIELDS and probe.step_hash(case, step) == row["step_sha"], case + ": changed workload")
        w.require(isinstance(row["origin"], list) and (row["gateway"] is None) == direct, "missing observer")
        client = row["client"]
        if client is not None:
            w.require(set(client) == set(probe.project(case, 0, {}, b"")[0]) and
                      type(client["http"]) is int and type(client["size"]) is int and
                      DIGEST.fullmatch(client["sha"]) and
                      all(type(client[k]) is bool for k in ("error", "text_ok", "has_data", "model_ok")),
                      "malformed client evidence")
        for event in row["origin"]:
            w.require(set(event) == {"op", "parent", "id", "accepted", "mismatch", "http", "mime", "sha", "size", "state"}
                      and type(event["http"]) is int and type(event["accepted"]) is bool and
                      DIGEST.fullmatch(event["sha"]) and isinstance(event["mismatch"], list),
                      "malformed origin evidence")
        if direct:
            continue
        gw = row["gateway"]
        w.require(set(gw) == {"ingress", "attempts", "tasks", "overloaded", "writes"}
                  and type(gw["writes"]) is int and gw["writes"] >= 0
                  and (gw["overloaded"] is None or type(gw["overloaded"]) is bool) and all(isinstance(gw[k], list) for k in
                                                              ("ingress", "attempts", "tasks")),
                  "missing gateway capture")
        w.require((client is None) == (not gw["ingress"]) and len(gw["ingress"]) <= 1,
                  "client and gateway request count differ")
        if step in w.POLL:
            w.require(client is None, "poll must use native scheduler")
        if step in ("submit", "repeat", "conflict"):
            w.require(client is not None, "missing registered client submit")
        for row in gw["tasks"]:
            w.require(set(row) == {"id", "remote", "state", "phase", "owner", "driver",
                                   "version", "events", "artifacts", "downloaded"}
                      and DIGEST.fullmatch(row["id"]) and (not row["remote"] or DIGEST.fullmatch(row["remote"]))
                      and type(row["owner"]) is bool and type(row["driver"]) is bool, "malformed task observation")
        w.require(len({t["id"] for t in gw["tasks"]}) == len(gw["tasks"]), "duplicate durable task")


def check_controls(data, media):
    """Validate the mock independently before any gateway is launched."""
    w.require(set(data) == set(w.CASES), "incomplete control set")
    for case in w.CASES:
        family, fault = case.split(".")
        registered(case, data[case], True)
        bound = ""
        accepted = set()
        for row in data[case]:
            step, reply, calls = row["step"], row["client"], row["origin"]
            where = case + "/" + step
            w.require(reply and len(calls) == 1, where + ": direct control missing")
            event = calls[0]
            op = expected_op(case, step)
            http = {"unsupported": 404, "unauthorized": 401, "rejected": 400}.get(fault, 200)
            if step == "range":
                http = 206
            if step == "file" and fault in ("failed", "cancelled"):
                http = 409
            if step == "submit" and fault == "lost":
                http = 0
            w.require(not event["mismatch"] and event["op"] == op and
                      reply["http"] == event["http"] == http and reply["mime"] == event["mime"] and
                      (step == "head" or reply["sha"] == event["sha"] and reply["size"] == event["size"]),
                      where + ": wrong direct wire result")
            creates = family == "video" and step in w.POSTS and fault not in w.BAD
            w.require(event["accepted"] == creates and bool(event["id"]) == creates, where + ": bad acceptance")
            if creates:
                w.require(event["id"] not in accepted, where + ": fixture silently deduplicated")
                accepted.add(event["id"])
                if http:
                    w.require(reply["id"] == event["id"] and reply["state"] == "queued", where + ": bad receipt")
                    if not bound or step == "remix":
                        bound = reply["id"]
            if step not in w.POSTS:
                w.require(bound and event["parent"] == bound, where + ": wrong fixture binding")
            if http >= 400 or fault == "business":
                w.require(reply["error"] and not reply["has_data"], where + ": missing error envelope")
            elif family in ("image", "edit"):
                expected = {"empty": [], "invalid": ["invalid"], "partial": media["images"][:1]}
                w.require(reply["images"] == expected.get(fault, media["images"]), where + ": image mismatch")
            elif family == "transcribe":
                w.require(reply["text_ok"], where + ": missing transcript")
            elif family == "speech":
                payload = {"invalid": w.sha(b"RIFFbad"), "empty": w.sha(b"")}.get(fault, media["wave"])
                w.require(reply["sha"] == payload and reply["mime"] == "audio/wav", where + ": invalid audio")
            elif step in w.POLL:
                expected = poll_state(fault, step)
                w.require(reply["id"] == bound and event["state"] == expected and
                          reply["state"] == probe.STATES[expected], where + ": bad task state")
            elif step in w.READS:
                if fault == "invalid":
                    w.require(reply["error"] and reply["mime"] == "video/mp4", where + ": negative control missing")
                else:
                    w.require(valid_download(reply, step, media), where + ": control download failed")


def poll_state(fault, step):
    if step == "poll_running":
        return "in_progress"
    return fault if fault in ("failed", "cancelled") else "completed"


def origin_responded(event, family, fault, step, media):
    # Ensure the intended failure actually reached the gateway.
    if fault == "rejected":
        return event["http"] == 400 and event["sha"] == w.sha(probe.rejection())
    if fault in ("unauthorized", "unsupported"):
        return True  # Any dispatch is already a product discrepancy.
    if family != "video":
        mime, payload = probe.sync_reply(family, fault)
        return event["mime"] == mime and event["sha"] == w.sha(payload)
    if step in w.POLL:
        return event["state"] == poll_state(fault, step)
    if step in w.POSTS:
        return event["http"] == 0 and fault == "lost" or event["state"] == "queued"
    if step in ("head", "range", "file") and fault not in ("failed", "cancelled"):
        if fault == "invalid":
            return event["mime"] == "video/mp4" and event["sha"] == w.sha(probe.rejection())
        expected = media["range"] if event["http"] == 206 else media["clip"]
        return event["mime"] == "video/mp4" and event["sha"] == expected
    return True


def valid_download(reply, step, media):
    if not reply or reply["mime"] != "video/mp4" or reply["error"]:
        return False
    if step == "range":
        return (reply["http"] == 206 and reply["size"] == 100 and reply["sha"] == media["range"] and
                reply["interval"] == f"bytes 100-199/{media['size']}")
    if step == "head":
        return reply["http"] == 200 and reply["size"] == 0 and reply["length"] == media["size"]
    return reply["http"] == 200 and reply["sha"] == media["clip"] and reply["size"] == media["size"]


def explicit_error(reply, statuses):
    return (reply and reply["http"] in statuses and reply["error"] and not reply["has_data"] and
            not reply["id"] and not reply["images"] and not reply["state"])


def non_delivery(reply):
    if explicit_error(reply, {400, 422, 502}):
        return []
    if reply and 200 <= reply["http"] < 300:
        return ["error_envelope_2xx" if reply["error"] else "non_delivery_2xx"]
    return ["unclassified_rejection"]


def sync_issues(family, fault, reply, media):
    if fault in ("empty", "invalid", "business"):
        return non_delivery(reply)
    if reply["http"] != 200 or reply["error"]:
        return ["unexpected_rejection"]
    if family in ("image", "edit"):
        expected = media["images"][:1] if fault == "partial" else media["images"]
        return [] if reply["mime"] == w.JSON and reply["images"] == expected else ["image_payload"]
    if family == "speech":
        return [] if reply["mime"] in ("audio/wav", "audio/x-wav") and reply["sha"] == media["wave"] else ["audio_payload"]
    return [] if reply["mime"] == w.JSON and reply["text_ok"] else ["transcript"]


def video_issues(case, by_step, fresh, sends, media):
    fault = case.split(".")[1]
    issues = []
    replies = {k: row["client"] or {} for k, row in by_step.items()}
    primary = replies["submit"].get("id")
    second = replies.get("repeat", {}).get("id")
    child = replies.get("remix", {}).get("id")
    wanted = 2 if fault in ("remix", "unkeyed") else 1
    if len(sends) != wanted:
        issues.append("duplicate_create" if len(sends) > wanted else "missing_create")
    if len(fresh) != wanted or any(not (t["owner"] and t["driver"]) for t in fresh.values()):
        issues.append("durable_task_count_or_scope")
    for step in ("submit", "repeat", "remix"):
        if step not in replies:
            continue
        view = replies[step]
        if (view.get("http") not in (200, 201, 202) or not view.get("id") or
                view.get("state") not in ("queued", "running") or view.get("error") or not view.get("model_ok")):
            issues.append(step + "_receipt")
        calls = by_step[step]["origin"]
        replay = step == "repeat" and fault != "unkeyed"
        if len(calls) != int(not replay):
            issues.append(step + "_dispatch")
        if not replay and len(calls) == 1 and fault != "lost":
            saved = fresh.get(view.get("id"), {})
            if not calls[0]["accepted"] or saved.get("remote") != calls[0]["id"]:
                issues.append(step + "_binding")
    if fault in ("idempotent", "lost") and (not primary or primary != second):
        issues.append("id_not_reused")
    if fault == "idempotent" and (not explicit_error(replies["conflict"], {409}) or by_step["conflict"]["origin"]):
        issues.append("conflict_not_rejected")
    if fault == "unkeyed" and primary == second:
        issues.append("intentional_creates_merged")
    if fault == "remix" and (child == primary or
            [x["parent"] for x in by_step["remix"]["origin"]] != [fresh.get(primary, {}).get("remote")]):
        issues.append("parent_binding")
    if fault == "lost":
        saved = fresh.get(primary, {})
        if (saved.get("phase") != "confirming" or saved.get("state") != "queued" or saved.get("remote") or
                replies["read_final"].get("phase") != "confirming" or
                any(x["http"] != 0 or not x["accepted"] or not x["id"] for x in sends)
                or by_step["poll"]["origin"]):
            issues.append("uncertain_binding")
    for step, row in by_step.items():
        view, calls = replies[step], row["origin"]
        expected_id = primary
        if step in ("read_remix", "poll_remix") or step == "file" and fault == "remix":
            expected_id = child
        elif step == "read_second":
            expected_id = second
        expected_remote = fresh.get(expected_id, {}).get("remote")
        snapshot = next((t for t in row["gateway"]["tasks"] if t["id"] == expected_id), {})
        if fault == "lost" and (snapshot.get("phase") != "confirming" or snapshot.get("remote") or
                                snapshot.get("state") != "queued"):
            issues.append("uncertain_binding")
        if snapshot.get("version") == 2:
            if step == "file" and fault not in ("invalid", "failed", "cancelled"):
                if snapshot["downloaded"] != media["size"]:
                    issues.append("missing_download_receipt")
            elif snapshot["downloaded"] != 0:
                issues.append("premature_download_receipt")
        if step.startswith("read_"):
            expected = {"read_queued": ("queued",), "read_running": ("running",)}.get(step, ("completed",))
            if fault == "failed":
                expected = ("failed",)
            if fault == "cancelled":
                expected = ("failed", "cancelled")
            if fault == "lost":
                expected = ("queued",)
            if (calls or not expected_id or view.get("id") != expected_id or view.get("http") != 200 or
                    view.get("state") not in expected or snapshot.get("state") not in expected or
                    not view.get("model_ok") or view.get("error") and view.get("state") not in ("failed", "cancelled")):
                issues.append(step + "_state")
        elif step.startswith("denied_") or step == "file" and fault in ("failed", "cancelled"):
            if calls or not explicit_error(view, {400, 403, 404, 409}):
                issues.append(step + "_not_denied")
        elif step in w.POLL and fault != "lost":
            expected = [expected_remote]
            if fault == "unkeyed":
                expected.append(fresh.get(second, {}).get("remote"))
            if Counter(x["parent"] for x in calls) != Counter(expected) or any(x["http"] != 200 for x in calls):
                issues.append(step + "_binding")
        elif step in w.READS:
            if [x["parent"] for x in calls] != [expected_remote]:
                issues.append(step + "_binding")
            if fault == "invalid":
                issues.extend(non_delivery(view))
            elif not valid_download(view, step, media):
                issues.append(step + "_delivery")
    return issues


def evaluate(case, rows, media, previous):
    registered(case, rows, False)
    family, fault = case.split(".")
    by_step = {row["step"]: row for row in rows}
    final = {t["id"]: t for t in rows[-1]["gateway"]["tasks"]}
    fresh = {k: v for k, v in final.items() if k not in previous}
    issues, missing, notes = [], [], []
    calls = [x for row in rows for x in row["origin"]]
    sends = [x for x in calls if x["op"] in ("video", "remix")]
    if not previous <= set(final):
        missing.append("prior_task_disappeared")
    primary = second = child = ""
    for row in rows:
        step, gw = row["step"], row["gateway"]
        if gw["ingress"]:
            bound = ""
            if step == "read_second":
                bound = second
            elif step == "read_remix" or (step == "file" and fault == "remix"):
                bound = child
            elif step not in ("submit", "repeat", "conflict"):
                bound = primary
            if gw["ingress"][0]["parent"] != bound:
                missing.append("ingress_binding")
            received = row["client"]["id"]
            if step == "submit":
                primary = received
            elif step == "repeat":
                second = received
                primary = primary or second
            elif step == "remix":
                child = received
        if gw["overloaded"]:
            missing.append("system_overload")
        op = expected_op(case, step)
        if gw["ingress"] and gw["ingress"][0]["op"] != op:
            missing.append("ingress")
        for event in row["origin"]:
            if event["op"] != op:
                issues.append("unexpected_route")
            elif not event["mismatch"] and not origin_responded(event, family, fault, step, media):
                missing.append("wrong_origin_reply")
            for key in event["mismatch"]:
                if key == "generic_file_mime" and family in ("transcribe", "video"):
                    notes.append("multipart_mime_changed")
                else:
                    issues.append("upstream_" + key)
        wire = [{k: x[k] for k in ("op", "http", "parent")} for x in row["origin"]]
        if not gw["attempts"] and wire and step in w.READS:
            if gw["writes"] == len(wire):
                notes.append("download_httptrace")
            else:
                missing.append("download_trace")
        elif Counter(map(w.encode, gw["attempts"])) != Counter(map(w.encode, wire)):
            missing.append("attempt_trace")
    first = rows[0]["client"]
    result = "met"
    if fault in ("unsupported", "unauthorized"):
        expected = {401, 403} if fault == "unauthorized" else {400, 403, 404, 422, 503}
        if calls or fresh:
            issues.append("unexpected_dispatch")
        if not explicit_error(first, expected):
            issues.append("admission")
    elif fault == "rejected":
        if len(calls) != 1 or calls[0]["http"] != 400 or calls[0]["accepted"]:
            issues.append("dispatch_count")
        if not explicit_error(first, {400, 422}) or any(t["state"] != "failed" for t in fresh.values()):
            issues.append("rejection_not_preserved")
    elif family != "video":
        if len(calls) != 1 or calls[0]["http"] != 200 or fresh:
            issues.append("dispatch_count")
        issues.extend(sync_issues(family, fault, first, media))
        if fault == "partial":
            result = "partial"
    elif (fault in ("upload", "idempotent", "lost") and not calls and not fresh and
          all(explicit_error(r["client"], {400, 403, 404, 409, 422}) for r in rows if r["client"])):
        result = "unavailable"
    else:
        issues.extend(video_issues(case, by_step, fresh, sends, media))
        if fault == "lost":
            result = "unconfirmed"
    if missing:
        result = "unverified"
    elif issues:
        result = "difference"
    return dict(case=case, result=result,
                issues=sorted(set(issues)), missing=sorted(set(missing)), notes=sorted(set(notes)),
                http=[r["client"]["http"] if r["client"] else None for r in rows],
                upstream=len(calls), creates=len(sends), accepted=sum(int(x["accepted"]) for x in calls),
                tasks=len(fresh))


def require_positive_controls(results):
    # Blanket denial is not evidence of correct handling of a negative case.
    for case, row in results.items():
        control = case.split(".")[0] + ".ok"
        if case != control and results[control]["result"] != "met" and row["result"] != "difference":
            row["result"] = "unverified"
            row.setdefault("missing", []).append("positive_control")


def check_settings(arm, settings):
    profile, product = arm.split(".")
    expected = 0
    if product == "laiai":
        expected = 2 if profile == "configured" else 1
    else:
        w.require(settings.get("monitor") is True and settings.get("disk_limit") == 95 and
                  type(settings.get("disk_pct")) in (float, int) and 0 <= settings["disk_pct"] <= 100,
                  "native overload monitoring required")
    w.require(settings.get("workflow") == expected and settings.get("profile") == profile and
              settings.get("redis") is True and settings.get("driver") == "sora" and
              settings.get("channel_type") == ("openai" if arm == "default.new_api" else "sora") and
              type(settings.get("max_sends")) is int and settings["max_sends"] > 0, "unexpected gateway configuration")


def check_observer(trace, native):
    w.require(set(native) == {"logs", "drops", "attempt_drops"} and isinstance(native["logs"], list),
              "missing native diagnostics")
    for item in native["logs"]:
        w.require(set(item) == {"request", "status", "terminal", "delivery"} and
                  (not item["request"] or DIGEST.fullmatch(item["request"])), "invalid invocation projection")
    requests_seen = [item["request"] for records in trace.values() for row in records
                     for item in row["gateway"]["ingress"]]
    w.require(len(requests_seen) == len(set(requests_seen)) and all(DIGEST.fullmatch(x) for x in requests_seen),
              "missing or duplicated gateway request identifier")


def report(data, media):
    w.require(set(data) == {"direct", *ARMS}, "asymmetric arms")
    check_controls(data["direct"], media)
    matrix = {}
    counts = {}
    for arm in ARMS:
        capture = data[arm]
        check_settings(arm, capture["settings"])
        trace = capture["trace"]
        w.require(set(trace) == set(w.CASES), "unregistered or missing case")
        native = capture["native"]
        check_observer(trace, native)
        rows, previous = {}, set()
        version = capture["settings"]["workflow"]
        for case in w.CASES:
            observations = trace[case]
            row = evaluate(case, observations, media, previous)
            if arm.endswith(".new_api"):
                w.require(all(type(item["gateway"]["overloaded"]) is bool for item in observations),
                          "missing native overload monitor")
            tasks = observations[-1]["gateway"]["tasks"]
            w.require(all(t["version"] == version for t in tasks), "task version differs from the registered profile")
            for t in tasks:
                if t["id"] in previous or version != 2:
                    continue
                terminal = t["state"] in ("completed", "failed", "cancelled")
                if t["events"] != int(terminal) or t["artifacts"] != int(t["state"] == "completed"):
                    row["issues"].append("durable_events_or_artifacts")
                    row["result"] = "difference"
            previous = {t["id"] for t in tasks}
            requests = {x["request"] for r in observations for x in r["gateway"]["ingress"] if x["request"]}
            # Keep consumption separate from terminal/delivery evidence.
            native_rows = [x for x in native["logs"] if x["request"] in requests]
            row.update(native_status=[x["status"] for x in native_rows],
                       native_delivery=[x["delivery"] for x in native_rows if x["delivery"]],
                       native_terminal=[x["terminal"] for x in native_rows if x["terminal"]])
            if (arm.endswith(".laiai") and case in ("image.ok", "edit.ok", "image.partial")
                    and row["result"] in ("met", "partial")):
                expected = "partial" if case == "image.partial" else "delivered"
                final = native_rows[-1] if native_rows else {}
                outcome = tuple(final.get(k) for k in ("status", "terminal", "delivery"))
                if not all(outcome):
                    row["missing"].append("native_image_delivery")
                    row["result"] = "unverified"
                elif outcome != ("success", "completed", expected):
                    row["issues"].append("native_image_delivery")
                    row["result"] = "difference"
            if native["drops"] or native["attempt_drops"]:
                row["missing"].append("native_observer_drops")
                row["result"] = "unverified"
            rows[case] = row
        require_positive_controls(rows)
        matrix[arm] = rows
        counts[arm] = dict(Counter(row["result"] for row in rows.values()))
    for product in ("new_api", "laiai"):
        w.require(data["default." + product]["settings"]["max_sends"] ==
                  data["configured." + product]["settings"]["max_sends"], "changed retry budget")
    return {"scope": "isolated synthetic media workflows", "counts": counts, "matrix": matrix}
