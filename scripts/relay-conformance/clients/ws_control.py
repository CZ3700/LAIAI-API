"""Exercise a deterministic WS warmup with the pinned Python SDK. Loopback only."""
import json
import os
import re
import sys
from pathlib import Path

from openai import OpenAI


def expect(value, reason):
    if not value:
        raise ValueError(reason)


def main():
    endpoint = os.environ["FIXTURE_URL"]
    target = os.environ["FIXTURE_TARGET"]
    expect(re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", endpoint), "loopback required")
    expect(target in {"direct", "candidate"}, "unknown control")
    sample = Path("sample.txt")
    expect(not sample.is_symlink() and sample.is_file(), "isolated sample required")
    ids, requests = [], []
    tools = [{"type": "function", "name": "mcp__fixture__read_sample", "strict": True,
              "parameters": {"type": "object", "properties": {}, "additionalProperties": False}}]
    with OpenAI(api_key=os.environ["FIXTURE_TOKEN"], base_url=endpoint + "/v1", max_retries=0, timeout=8) as api:
        with api.responses.connect(max_retries=0, websocket_connection_options={"proxy": None}) as conn:
            def turn(**kwargs):
                conn.send({"type": "response.create", "model": "gpt-4o-mini", "store": False, "tools": tools, **kwargs})
                request_id = None
                for _ in range(64):
                    event = conn.recv()
                    if target == "candidate":
                        current = getattr(event, "request_id", None)
                        expect(current and current not in requests and request_id in (None, current), "bad request identity")
                        request_id = current
                    if event.type in ("error", "response.failed", "response.incomplete", "response.cancelled"):
                        raise ValueError("unsuccessful terminal")
                    if event.type != "response.completed":
                        continue
                    response = event.response
                    expect(response.id and response.id not in ids and response.status == "completed", "bad response identity")
                    ids.append(response.id)
                    if request_id:
                        requests.append(request_id)
                    return response
                raise ValueError("no terminal received")

            parent = {}
            if target == "candidate":
                seed = turn(generate=False, input=[{"role": "user", "content": "synthetic setup"}])
                expect(not seed.output and seed.usage.input_tokens == seed.usage.output_tokens == seed.usage.total_tokens == 0,
                       "warmup produced usage")
                parent["previous_response_id"] = seed.id
            read = turn(input="Read the fixed sample.", **parent)
            expect(len(read.output) == 1, "unexpected tool count")
            call = read.output[0]
            expect(call.type == "function_call" and call.name == tools[0]["name"] and call.call_id
                   and json.loads(call.arguments) == {}, "unexpected tool request")
            value = sample.read_text().strip()
            expect(value == "fixture-314159", "unexpected sample")
            compact = turn(previous_response_id=read.id, input=[
                {"type": "function_call_output", "call_id": call.call_id, "output": value},
                {"type": "compaction_trigger"},
            ])
            expect(len(compact.output) == 1 and compact.output[0].type == "compaction", "window required")
            final = turn(input=[compact.output[0].to_dict()])
            expect(final.output_text == value, "missing compacted tool result")
    return {"passed": True, "terminal": "response.completed", "tool_count": 1, "response_ids": ids,
            "request_ids": requests, "generate_false": target == "candidate"}


if __name__ == "__main__":
    try:
        print(json.dumps(main()))
    except Exception as err:
        print(json.dumps({"passed": False, "error": type(err).__name__, "line": err.__traceback__.tb_lineno}))
        sys.exit(1)
