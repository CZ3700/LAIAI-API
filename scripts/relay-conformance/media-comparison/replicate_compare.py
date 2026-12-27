"""Replicate FLUX URL-mode comparison. Never resolve or download the returned test URL."""

import csv
import io
import json
import subprocess
import sys
from collections import Counter

import evidence
import probe
import run
import workload as w
from video_capture import exchange

MODEL = "black-forest-labs/flux-1.1-pro"
SUBMIT = "/v1/models/" + MODEL + "/predictions"
POLL = "/v1/predictions/prediction_g2"
PROMPT = "a sunset"
DELIVERY = "https://fixture.invalid/replicate/output.png"
INVALID = ("conflict", "count", "shape", "prompt_conflict")
DIRECT = ("flat", "nested", "extra", "mixed", "repeated", "nested_prompt", "pending", "rejected", "failed")
CASES = ("unauthorized", "unsupported", *DIRECT, *INVALID)
OPTIONS = dict(seed=37, output_format="png", prompt_upsampling=True)
PRODUCTS = ("new_api", "laiai")


def request(case):
    w.require(case in CASES, "unrecognized case")
    payload = dict(model=MODEL, prompt=PROMPT, response_format="url")
    if case == "unsupported":
        payload["model"] = "unknown-image-model-g2"
    elif case == "nested_prompt":
        del payload["prompt"]
        payload["input"] = dict(prompt=PROMPT, **OPTIONS)
    elif case in ("nested", "extra"):
        payload["input" if case == "nested" else "extra_fields"] = OPTIONS
    elif case == "mixed":
        payload.update(output_format="png", input=dict(seed=37), extra_fields=dict(prompt_upsampling=True))
    elif case == "repeated":
        payload.update(**OPTIONS, input=OPTIONS, extra_fields=OPTIONS)
    elif case == "conflict":
        payload.update(seed=11, input=dict(seed=22))
    elif case == "count":
        payload.update(n=1, input=dict(num_outputs=2))
    elif case == "shape":
        payload.update(extra_fields="unexpected")
    elif case == "prompt_conflict":
        payload.update(input=dict(prompt="a sunrise"))
    else:
        payload.update(OPTIONS)
    return w.encode(payload)


def expected(case):
    return dict(prompt=PROMPT, **OPTIONS) if case in DIRECT else None


def digest(case):
    return w.sha(w.encode(["POST", w.PATHS["image"], case, w.sha(request(case))]))


def matches(case, payload):
    if case not in DIRECT:
        return False
    try:
        obj = w.parse(payload)
    except ValueError:
        return False
    if not isinstance(obj, dict) or obj.keys() != {"input"}:
        return False
    args = obj["input"]
    # A gateway may explicitly record the single default output. Test
    # equivalence here without claiming acceptance by any real model.
    if isinstance(args, dict) and type(args.get("num_outputs")) is int and args["num_outputs"] == 1:
        args.pop("num_outputs")
    return w.encode(args) == w.encode(expected(case))


def response(case, op):
    if case == "rejected":
        return 400, w.encode(dict(error=dict(code="invalid_argument", message="invalid argument")))
    data = dict(id="prediction_g2", status="succeeded", output=DELIVERY)
    if case == "pending" and op == "submit":
        data.update(status="processing", output=None)
    if case == "failed":
        data.update(status="failed", output=None, error=dict(message="generation failed"))
    return (201 if op == "submit" else 200), w.encode(data)


def event(op, code, matches, payload, body):
    return dict(op=op, http=code, matches=matches, request_sha=w.sha(body), reply_sha=w.sha(payload))


class Prediction(probe.Origin):
    def handle_wire(self, method, path, headers, body):
        with self.lock:
            w.require(self.active is not None, "out-of-window image request")
            case, _ = self.active
            authorized = headers.get_all("Authorization", []) == ["Bearer " + w.UPSTREAM] and not headers.get(
                "Cookie"
            )
            if path == SUBMIT and method == "POST":
                op = "submit"
                valid = (
                    headers.get("Content-Type", "").partition(";")[0] == w.JSON
                    and headers.get("Prefer") in ("wait", "wait=60")
                    and matches(case, body)
                )
            elif path == POLL and method == "GET":
                op = "poll"
                valid = (
                    case == "pending"
                    and not body
                    and len(self.events) == 1
                    and self.events[0]["matches"]
                    and self.events[0]["op"] == "submit"
                )
            else:
                op, valid = "unknown", False
            valid = valid and authorized
            code, payload = response(case, op) if valid else response("rejected", op)
            if not authorized:
                code = 401
            self.events.append(event(op, code, valid, payload, body))
            return code, w.JSON, payload, {}


def origin():
    return probe.origin(b"", Prediction)


def direct(server):
    records = {}
    for case in DIRECT:
        with server.capture(case, "control") as calls:
            for op in ("submit", "poll") if case == "pending" else ("submit",):
                method, path, body = (
                    ("POST", SUBMIT, w.encode(dict(input=expected(case))))
                    if op == "submit"
                    else ("GET", POLL, b"")
                )
                headers = {"Prefer": "wait=60"} if op == "submit" else {}
                code, _, reply = exchange(
                    server.url, method, path, body, w.JSON, "Bearer " + w.UPSTREAM, headers
                )
                w.require((code, reply) == response(case, op), "invalid Replicate control")
            records[case] = calls
    return records


def check_direct(records):
    w.require(records.keys() == set(DIRECT), "missing Replicate controls")
    for case in DIRECT:
        expected_wire = []
        for op in ("submit", "poll") if case == "pending" else ("submit",):
            code, payload = response(case, op)
            body = w.encode(dict(input=expected(case))) if op == "submit" else b""
            expected_wire.append(event(op, code, True, payload, body))
        w.require(w.encode(records[case]) == w.encode(expected_wire), "broken Replicate control")


def client(code, headers, body):
    try:
        data = w.parse(body)
    except ValueError:
        data = None
    if not isinstance(data, dict):
        data = {}
    items = data.get("data")
    delivered = (
        code in (200, 201)
        and headers.get("content-type", "").partition(";")[0] == w.JSON
        and "location" not in headers
        and not data.get("error")
        and isinstance(items, list)
        and len(items) == 1
        and isinstance(items[0], dict)
        and items[0].get("url") == DELIVERY
        and not items[0].get("b64_json")
    )
    return dict(
        http=code,
        delivered=delivered,
        valid_error=bool(
            code >= 400
            and data.get("error")
            and not items
            and "location" not in headers
            and DELIVERY.encode() not in body
        ),
        body_sha=w.sha(body),
    )


def exercise(server, gateway):
    trace = {}
    for case in CASES:
        auth = "" if case == "unauthorized" else "Bearer " + gateway.tokens[0]
        with server.capture(case, "image") as calls:
            code, headers, body = exchange(gateway.url, "POST", w.PATHS["image"], request(case), w.JSON, auth)
            w.require(
                not any(s.encode() in body for s in (*gateway.tokens, w.UPSTREAM)), "unexpected private marker"
            )
            obs = gateway.control("sample")
        trace[case] = [
            dict(step_sha=digest(case), client=client(code, headers, body), origin=calls, gateway=obs)
        ]
    return trace


def judge(case, records, controls, product):
    w.require(len(records) == 1 and records[0]["step_sha"] == digest(case), "changed Replicate client input")
    data = records[0]
    gw, received, calls = data["gateway"], data["client"], data["origin"]
    w.require(
        len(gw["ingress"]) == 1
        and gw["ingress"][0]["op"] == "image"
        and not gw["ingress"][0]["parent"]
        and not gw["tasks"],
        "wrong gateway observation",
    )
    w.require(
        (product == "new_api" and type(gw["overloaded"]) is bool)
        or (product == "laiai" and gw["overloaded"] is None),
        "missing overload information",
    )
    w.require(
        received.keys() == {"http", "delivered", "valid_error", "body_sha"}
        and type(received["http"]) is int
        and all(type(received[k]) is bool for k in ("delivered", "valid_error"))
        and evidence.DIGEST.fullmatch(received["body_sha"]),
        "bad Replicate response",
    )
    issues, missing = [], []
    if gw["overloaded"]:
        missing.append("overloaded")
    if Counter(c["http"] for c in calls) != Counter(a["http"] for a in gw["attempts"]):
        missing.append("trace")
    if len(calls) != len(controls.get(case, [])):
        issues.append("wire_count")
    for call, control in zip(calls, controls.get(case, [])):
        w.require(
            call.keys() == control.keys() and evidence.DIGEST.fullmatch(call["request_sha"]),
            "missing observation",
        )
        if any(call[k] != control[k] for k in ("http", "reply_sha", "op", "matches")):
            issues.append("wire_contract")
    if case in DIRECT and case not in ("failed", "rejected"):
        if not received["delivered"] or received["http"] not in (200, 201):
            issues.append("url_delivery")
    else:
        statuses = {
            "unauthorized": {401, 403},
            "unsupported": {400, 403, 404, 422, 503},
            "failed": {400, 422, 502},
            "rejected": {400, 422},
        }.get(case, {400, 422})
        if not received["valid_error"] or received["http"] not in statuses or received["delivered"]:
            issues.append("refusal")
    return dict(
        result="unverified" if missing else "difference" if issues else "met",
        issues=sorted(set(issues)),
        missing=missing,
        http=received["http"],
        outbound=len(calls),
        delivered=received["delivered"],
    )


def summarize(bundle):
    run.check_inputs(bundle["inputs"])
    w.require(bundle["inputs"]["replicate_plan"] == registration(), "unexpected image profile")
    records = bundle["observations"]
    w.require(records.keys() == {"direct", *PRODUCTS}, "incomplete Replicate evidence")
    check_direct(records["direct"])
    buf = io.StringIO()
    writer = csv.writer(buf, delimiter="\t", lineterminator="\n")
    writer.writerow(["product", "case", "result", "http", "outbound", "delivered", "issues", "missing"])
    matrix = {}
    counts = {}
    for product in PRODUCTS:
        arm = records[product]
        cfg, trace, native = arm["settings"], arm["trace"], arm["native"]
        w.require(
            cfg["driver"] == cfg["channel_type"] == cfg["profile"] == "replicate"
            and cfg["model"] == MODEL
            and cfg["redis"] is True
            and type(cfg["max_sends"]) is int
            and cfg["max_sends"] > 0,
            "unexpected image binding",
        )
        if product == "new_api":
            w.require(
                cfg["monitor"] is True
                and cfg["code"] == 56
                and cfg["disk_limit"] == 95
                and 0 <= cfg["disk_pct"] <= 100,
                "missing Replicate channel or overload checks",
            )
        w.require(trace.keys() == set(CASES), "unregistered image plan")
        evidence.check_observer(trace, native)
        w.require(not native["drops"] and not native["attempt_drops"], "native observer dropped data")
        matrix[product] = {}
        for case in CASES:
            row = judge(case, trace[case], records["direct"], product)
            matrix[product][case] = row
            writer.writerow(
                [
                    product,
                    case,
                    row["result"],
                    row["http"],
                    row["outbound"],
                    row["delivered"],
                    ",".join(row["issues"]),
                    ",".join(row["missing"]),
                ]
            )
        counts[product] = Counter(r["result"] for r in matrix[product].values())
    table = buf.getvalue().encode()
    return dict(
        scope="configured FLUX 1.1 Pro URL delivery only",
        counts=counts,
        matrix=matrix,
        candidate=bundle["inputs"]["candidate"],
        reference=bundle["inputs"]["reference"],
        observations_sha256=w.sha(w.encode(bundle)),
        matrix_sha256=w.sha(table),
    ), table


def registration():
    return w.sha(w.encode({case: digest(case) for case in CASES}))


def collect(args):
    w.require(not args.out.exists(), "output directory must not exist")
    print("Registration", registration(), flush=True)
    with origin() as service:
        records = dict(direct=direct(service))
    check_direct(records["direct"])
    with run.gateway_builds(args) as (meta, binary_for):
        meta["replicate_plan"] = registration()
        for product in PRODUCTS:
            print("Recording", product, flush=True)
            binary = binary_for(product)
            with origin() as service, run.isolated_arm(args, binary, "replicate", service.url) as gateway:
                records[product] = dict(
                    settings=gateway.settings, trace=exercise(service, gateway), native=gateway.finish()
                )
    bundle = dict(inputs=meta, observations=records)
    return run.save_capture(args.out, bundle, summarize)


if __name__ == "__main__":
    try:
        args = run.arguments(__doc__)
        result = run.verify(args.out, summarize) if args.verify else collect(args)
        print("Evidence verified", json.dumps(result["counts"], sort_keys=True))
        if args.fail_on_difference and any(set(x) - {"met"} for x in result["counts"].values()):
            sys.exit(2)
    except (ValueError, KeyError, OSError, RuntimeError, subprocess.SubprocessError) as exc:
        sys.exit(str(exc))
