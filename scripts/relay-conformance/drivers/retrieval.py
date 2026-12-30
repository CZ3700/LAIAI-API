"""Independent retrieval expectations for the G2 gateway fixtures."""

import csv
import hashlib
from io import StringIO
import json
import re


SCOPE = "G2 synthetic embeddings and rerank, pinned registrations, explicit endpoints"
DOCS = ("海", "风", "海")
GATEWAY_ONLY = ("unauthorized", "unrouted")
CORRUPT = {"duplicate", "bounds", "missing", "width", "excess", "document"}


def profiles():
    return [
        dict(id=key, operation=operation, provider=provider, model=model, target=target, reference=ref)
        for key, operation, provider, model, target, ref in (
            (34, "rerank", "cohere", "g2-rank-34", "/compatibility/v1", ""),
            (38, "rerank", "jina", "g2-rank-38", "/v1", ""),
            (38, "embeddings", "jina", "g2-embed-38", "/v1", ""),
            (44, "embeddings", "openai", "m3e-g2-44", "/v1", "/v1"),
        )
    ]


def cases(p, direct=False):
    prefix = ("ok", "refused") if direct else ("ok", "refused", *GATEWAY_ONLY)
    if p["operation"] == "rerank":
        return (*prefix, "duplicate", "bounds", "excess", "document")
    return (*prefix, "reverse", "duplicate", "bounds", "missing", "width")


def canonical(value):
    return json.dumps(value, ensure_ascii=False, allow_nan=False, separators=(",", ":"), sort_keys=True)


def contents(operation, kind, direct):
    if operation == "embeddings":
        vectors = [[0, [0.25, -0.5]], [1, [0.75, 0.125]]]
        if kind == "reverse" and direct:
            vectors.reverse()
        if kind == "missing":
            vectors.pop()
        if kind == "width":
            vectors[1][1].append(0.625)
        if kind in ("duplicate", "bounds"):
            vectors[1][0] = 0 if kind == "duplicate" else 2
        return vectors
    order = [2, 0]
    if kind == "duplicate":
        order[1] = 2
    if kind == "bounds":
        order[1] = 3
    if kind == "excess":
        order.append(1)
    result = [
        [idx, score, DOCS[idx] if idx < len(DOCS) else "风"]
        for idx, score in zip(order, (0.875, 0.625, 0.25))
    ]
    if kind == "document":
        result[0][2] = DOCS[1]
    return result


def expected(p, kind, direct=False):
    operation = p["operation"]
    status = {"unauthorized": 401, "unrouted": 503, "refused": 400}.get(kind, 200)
    if kind in CORRUPT and not direct:
        status = 502
    calls = (
        []
        if kind in GATEWAY_ONLY
        else [
            dict(
                path="/v1/" + operation,
                model=p["model"],
                stream=False,
                post=True,
                matches=True,
                auth="bearer",
            )
        ]
    )
    items = contents(operation, kind, direct) if status == 200 else []
    return dict(
        id=p["id"],
        operation=operation,
        kind=kind,
        status=status,
        valid=True,
        mime="application/json",
        error=status != 200,
        calls=calls,
        model=p["model"] if items and operation == "embeddings" else "",
        indices=[v[0] for v in items],
        digest=hashlib.sha256(canonical(items).encode()).hexdigest() if items else "",
    )


def failures(p, row, direct):
    kind = row["kind"]
    want = expected(p, kind, direct)
    if kind == "unrouted" and row["status"] in (400, 403, 404, 422, 503):
        want["status"] = row["status"]
    if p["operation"] == "rerank" and want["status"] == 200 and row["model"] == p["model"]:
        want["model"] = p["model"]
    errors = []
    if not direct and kind in CORRUPT and 200 <= row["status"] < 300:
        errors.append("false_success")
    for field, value in want.items():
        if canonical(value) != canonical(row[field]):
            errors.append("wire" if field == "calls" else field)
    return errors


def index(rows, direct=False):
    output = {}
    expected_keys = {(p["id"], p["operation"], k) for p in profiles() for k in cases(p, direct)}
    sample = expected(profiles()[0], "ok")
    fields = sample["calls"][0]
    for row in rows:
        if (
            not isinstance(row, dict)
            or row.keys() != sample.keys()
            or any(type(row[k]) is not type(v) for k, v in sample.items())
            or any(type(idx) is not int for idx in row["indices"])
            or (row["digest"] and not re.fullmatch("[a-f0-9]{64}", row["digest"]))
        ):
            raise ValueError("invalid retrieval witness")
        for call in row["calls"]:
            if (
                not isinstance(call, dict)
                or call.keys() != fields.keys()
                or any(type(call[k]) is not type(v) for k, v in fields.items())
            ):
                raise ValueError("invalid retrieval dispatch")
        key = row["id"], row["operation"], row["kind"]
        if key not in expected_keys or key in output:
            raise ValueError("duplicate or unexpected retrieval row")
        output[key] = row
    if output.keys() != expected_keys:
        raise ValueError("incomplete retrieval matrix")
    return output


def exports(labels, results):
    tab = StringIO()
    writer = csv.writer(tab, delimiter="\t", lineterminator="\n")
    writer.writerow(["类型", "参考标签", "配置", "操作", "样本", *results])
    correct = dict.fromkeys(results, 0)
    passed = dict.fromkeys(results, 0)
    false_successes = dict.fromkeys(results, 0)
    for p in profiles():
        complete = dict.fromkeys(results, True)
        for kind in cases(p):
            values = []
            key = p["id"], p["operation"], kind
            for arm, rows in results.items():
                if arm == "direct" and kind in GATEWAY_ONLY:
                    values.append("仅网关")
                    continue
                row = rows[key]
                reasons = failures(p, row, arm == "direct")
                values.append(str(row["status"]) + " " + (",".join(reasons) or "通过"))
                complete[arm] &= not reasons
                correct[arm] += int(not reasons)
                false_successes[arm] += int("false_success" in reasons)
            writer.writerow([p["id"], labels[p["id"]], p["provider"], p["operation"], kind, *values])
        for arm in results:
            passed[arm] += int(complete[arm])
    if passed["direct"] != len(profiles()):
        raise ValueError("invalid retrieval control")
    return tab.getvalue().encode(), dict(
        selected=len(profiles()),
        labels=len({p["id"] for p in profiles()}),
        passed=passed,
        correct=correct,
        false_successes=false_successes,
        samples={arm: len(rows) for arm, rows in results.items()},
    )
