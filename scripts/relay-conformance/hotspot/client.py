"""Independent open-loop HTTP client. Synthetic keys only arrive on stdin."""

import hashlib
import http.client
import json
import socket
import sys
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path


def phases(mode):
    if mode == "smoke":
        return [("warmup", 1), ("control", 1), ("steady", 1), ("burst", 1),
                ("recovery1", 1), ("recovery2", 1)]
    if mode == "full":
        return [("warmup", 10), ("control", 30), ("steady", 30), ("burst", 30)] + [
            (f"recovery{i}", 10 if i < 6 else 9) for i in range(1, 7)]
    raise ValueError("invalid mode")


def schedule(mode):
    rows = []
    start = 0
    for phase, seconds in phases(mode):
        rate = 60 if phase == "burst" else 20
        for i in range(rate * seconds):
            slot = i % 10
            org = {2: "B", 7: "C"}.get(slot, "A")
            if phase == "control" and org == "A":
                continue
            slow = slot == (0, 1, 3, 4, 5, 6, 8, 9)[(i // 10) % 8]
            rows.append(dict(id=len(rows) + 1, phase=phase, org=org, slow=slow,
                             due_us=start + i * 1_000_000 // rate))
        start += seconds * 1_000_000
    return rows


def now_us():
    return time.monotonic_ns() // 1000


def parse_stream(response, row, origin, slow):
    digest = hashlib.sha256()
    frames = 0
    stop = done = False
    # Our upstream emits single-line SSE data records. Empty/comment records
    # never imply progress or a successful completion.
    while True:
        line = response.readline(16_384)
        if not line:
            break
        line = line.rstrip(b"\r\n")
        if not line or line.startswith(b":"):
            continue
        if done or not line.startswith(b"data:"):
            raise ValueError("unexpected record")
        payload = line[5:].strip()
        if payload == b"[DONE]":
            if not stop:
                raise ValueError("missing stop")
            done = True
            continue
        event = json.loads(payload)
        choice, = event["choices"]
        if stop or choice["index"] != 0:
            raise ValueError("unexpected choice")
        if choice.get("finish_reason") == "stop":
            if choice["delta"] or frames != 16:
                raise ValueError("bad terminal")
            stop = True
            continue
        if choice.get("finish_reason") is not None or frames >= 16:
            raise ValueError("bad frame")
        part = choice["delta"]["content"].encode()
        if not frames:
            row["first_us"] = now_us() - origin
        digest.update(part)
        frames += 1
        if slow:
            time.sleep(0.032)
    if not done:
        raise ValueError("truncated")
    row.update(frames=frames, digest=digest.hexdigest())


def request(row, server, key, origin):
    row = row.copy()
    conn = http.client.HTTPConnection("127.0.0.1", server, timeout=4)
    row["start_us"] = now_us() - origin
    try:
        conn.connect()
        if row["slow"]:
            conn.sock.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 16_384)
        body = {"model": "test-model", "max_tokens": 128, "stream": True,
                "messages": [{"role": "user", "content": str(row["id"])}]}
        conn.request("POST", "/v1/chat/completions", json.dumps(body),
                     {"Authorization": "Bearer " + key, "Content-Type": "application/json"})
        with conn.getresponse() as response:
            row.update(status=response.status, request_id=response.getheader("X-Request-Id"),
                       header_us=now_us() - origin)
            if response.status == 200 and response.headers.get_content_type() == "text/event-stream":
                parse_stream(response, row, origin, row["slow"])
            elif response.status == 429 and json.loads(response.read(16_384)).get("error"):
                row["retry_s"] = int(response.getheader("Retry-After"))
            else:
                raise ValueError("unexpected response")
    except Exception as error:
        row["failure"] = type(error).__name__
    finally:
        row["end_us"] = now_us() - origin
        conn.close()
    return row


def main():
    cfg = json.load(sys.stdin)
    plan = schedule(cfg["mode"])
    dest = Path(cfg["out"])
    with (dest / "schedule.json").open("x") as f:
        json.dump(plan, f)
    with ThreadPoolExecutor(max_workers=48) as pool, (dest / "client.jsonl").open("x") as out:
        origin = now_us()
        futures = []
        for row in plan:
            delay = origin + row["due_us"] - now_us()
            if delay > 0:
                time.sleep(delay / 1_000_000)
            futures.append(pool.submit(request, row, cfg["port"], cfg["keys"][row["org"]], origin))
        for future in futures:
            print(json.dumps(future.result()), file=out)


if __name__ == "__main__":
    main()
