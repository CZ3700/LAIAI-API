"""Run against an owned loopback server only. Each result is a business scenario."""
import base64
import json
import os
import re
import sys

endpoint = os.environ["FIXTURE_URL"]
if not re.fullmatch(r"http://127\.0\.0\.1:[0-9]{1,5}", endpoint):
    raise SystemExit("local gateway required")
key = os.environ["FIXTURE_TOKEN"]
png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO5/aZEAAAAASUVORK5CYII="
failed = False


def run(name, action):
    global failed
    before = os.path.getsize(os.environ["FIXTURE_TRACE"])
    try:
        result = action()
        row = {"scenario": name, "passed": True, "result": result}
    except Exception as err:
        failed = True
        # No exception text, prompts or signed headers in the comparison report.
        row = {"scenario": name, "passed": False, "error": type(err).__name__}
        if isinstance(getattr(err, "status_code", None), int):
            row["status"] = err.status_code
        tb = err.__traceback__
        while tb.tb_next and tb.tb_next.tb_frame.f_code.co_filename == __file__:
            tb = tb.tb_next
        row["line"] = tb.tb_lineno
    row["wire_offset"] = [before, os.path.getsize(os.environ["FIXTURE_TRACE"])]
    print(json.dumps(row, sort_keys=True), flush=True)


def openai_suite():
    from openai import OpenAI, AuthenticationError
    from jsonschema import validate

    chat, responses = "gpt-4o", "gpt-4o-mini"
    client = OpenAI(api_key=key, base_url=endpoint + "/v1", max_retries=0, timeout=8)
    schema = {"type": "object", "properties": {"ok": {"type": "boolean"}},
              "required": ["ok"], "additionalProperties": False}
    strict = {"name": "receipt", "schema": schema, "strict": True}
    function = {"name": "read_sample", "strict": True, "parameters": {
        "type": "object", "properties": {"slot": {"type": "integer"}},
        "required": ["slot"], "additionalProperties": False}}
    chat_input = [{"role": "user", "content": "LOCAL_SDK"}]
    chat_format = {"type": "json_schema", "json_schema": strict}
    response_format = {"format": {"type": "json_schema", **strict}}

    def check(text):
        validate(json.loads(text), schema)
        assert text == '{"ok":true}'

    def chat_json():
        answer = client.chat.completions.create(model=chat, messages=chat_input, response_format=chat_format)
        assert answer.model == chat and answer.id == "chatcmpl_fixture" and len(answer.choices) == 1
        assert answer.choices[0].finish_reason == "stop"
        check(answer.choices[0].message.content)
        assert answer.usage.total_tokens == 20
        return {"id": answer.id, "finish": "stop", "usage": answer.usage.model_dump(exclude_none=True)}

    def chat_stream():
        chunks = list(client.chat.completions.create(
            model=chat, messages=chat_input, response_format=chat_format, stream=True,
            stream_options={"include_usage": True}))
        choices = [choice for chunk in chunks for choice in chunk.choices]
        check("".join(c.delta.content or "" for c in choices))
        assert [c.finish_reason for c in choices if c.finish_reason] == ["stop"]
        assert all(c.id == "chatcmpl_fixture" and c.model == chat for c in chunks)
        assert [c.usage.total_tokens for c in chunks if c.usage] == [20]
        return {"events": ["delta", "stop", "usage"], "id": chunks[0].id}

    def chat_parallel():
        answer = client.chat.completions.create(
            model=chat, messages=chat_input, tools=[{"type": "function", "function": function}],
            parallel_tool_calls=True)
        assert answer.choices[0].finish_reason == "tool_calls"
        return chat_follow(answer.choices[0].message.model_dump(exclude_none=True))

    def chat_follow(msg):
        calls = msg["tool_calls"]
        assert [(c["id"], c["function"]["name"], json.loads(c["function"]["arguments"])) for c in calls] == [
            ("c1", "read_sample", {"slot": 1}), ("c2", "read_sample", {"slot": 2})]
        history = [*chat_input, msg, *[
            {"role": "tool", "tool_call_id": c["id"], "content": c["id"]} for c in reversed(calls)]]
        reply = client.chat.completions.create(model=chat, messages=history, response_format=chat_format)
        assert reply.choices[0].finish_reason == "stop"
        check(reply.choices[0].message.content)
        return {"calls": ["c1", "c2"], "results": ["c2", "c1"], "finish": "stop"}

    def chat_parallel_stream():
        chunks = list(client.chat.completions.create(
            model=chat, messages=chat_input, tools=[{"type": "function", "function": function}],
            parallel_tool_calls=True, stream=True, stream_options={"include_usage": True}))
        calls, order, finishes = {}, [], []
        for chunk in chunks:
            assert chunk.id == "chatcmpl_fixture" and chunk.model == chat
            for choice in chunk.choices:
                assert choice.index == 0 and not finishes
                for delta in choice.delta.tool_calls or []:
                    i = delta.index
                    order.append(i)
                    if i not in calls:
                        assert delta.id == f"c{i+1}" and delta.type == "function"
                        assert delta.function.name == "read_sample"
                        calls[i] = {"id": delta.id, "type": delta.type, "function": {
                            "name": delta.function.name, "arguments": ""}}
                    assert delta.id in (None, calls[i]["id"])
                    assert delta.function.name in (None, "read_sample")
                    calls[i]["function"]["arguments"] += delta.function.arguments
                if choice.finish_reason:
                    finishes.append(choice.finish_reason)
        assert order == [0, 1, 0, 1] and finishes == ["tool_calls"]
        assert [c.usage.total_tokens for c in chunks if c.usage] == [20]
        result = chat_follow({"role": "assistant", "tool_calls": [calls[0], calls[1]]})
        return {**result, "fragments": order}


    def responses_json():
        answer = client.responses.create(model=responses, input="LOCAL_SDK", text=response_format)
        assert answer.model == responses and answer.id == "resp_sdk" and answer.status == "completed"
        check(answer.output_text)
        assert answer.usage.total_tokens == 40
        return {"id": answer.id, "finish": answer.status, "usage": answer.usage.model_dump(exclude_none=True)}

    def responses_stream():
        events = list(client.responses.create(model=responses, input="LOCAL_SDK",
                                             text=response_format, stream=True))
        check("".join(e.delta for e in events if e.type == "response.output_text.delta"))
        types = [e.type for e in events]
        assert types == ["response.created", "response.output_item.added", "response.content_part.added",
                         "response.output_text.delta", "response.output_text.done", "response.content_part.done",
                         "response.output_item.done", "response.completed"]
        terminal = events[-1].response
        assert events[0].response.id == terminal.id == "resp_sdk"
        assert terminal.status == "completed" and terminal.usage.total_tokens == 40
        return {"events": types, "id": terminal.id}

    def responses_parallel():
        answer = client.responses.create(model=responses, input="LOCAL_SDK", parallel_tool_calls=True,
                                         tools=[{"type": "function", **function}])
        assert answer.status == "completed"
        return responses_follow(answer.output)

    def responses_follow(calls):
        assert [(c.call_id, c.name, json.loads(c.arguments)) for c in calls] == [
            ("c1", "read_sample", {"slot": 1}), ("c2", "read_sample", {"slot": 2})]
        outputs = [{"type": "function_call_output", "call_id": c.call_id, "output": c.call_id}
                   for c in reversed(calls)]
        final = client.responses.create(model=responses, input=[*calls, *outputs], text=response_format)
        assert final.status == "completed"
        check(final.output_text)
        return {"calls": ["c1", "c2"], "results": ["c2", "c1"], "finish": "completed"}

    def responses_parallel_stream():
        events = list(client.responses.create(model=responses, input="LOCAL_SDK",
                                             parallel_tool_calls=True, stream=True,
                                             tools=[{"type": "function", **function}]))
        assert events[0].type == "response.created" and events[0].response.id == "resp_tools"
        assert events[-1].type == "response.completed"
        final = events[-1].response
        assert final.status == "completed" and final.id == "resp_tools" and final.usage.total_tokens == 40
        assert [e.sequence_number for e in events] == list(range(len(events)))
        items, order, done, closed = {}, [], [], []
        for e in events[1:-1]:
            i = e.output_index
            if e.type == "response.output_item.added":
                assert i not in items and e.item.id == f"fc_c{i+1}" and e.item.call_id == f"c{i+1}"
                assert e.item.name == "read_sample" and e.item.arguments == ""
                items[i] = ""
            elif e.type == "response.function_call_arguments.delta":
                assert i not in done and e.item_id == f"fc_c{i+1}"
                items[i] += e.delta
                order.append(i)
            elif e.type == "response.function_call_arguments.done":
                assert e.item_id == f"fc_c{i+1}" and items[i] == e.arguments
                done.append(i)
            else:
                assert e.type == "response.output_item.done" and i in done and e.item == final.output[i]
                assert items[i] == e.item.arguments
                closed.append(i)
        assert order == [0, 1, 0, 1] and done == closed == [1, 0]
        return {**responses_follow(final.output), "fragments": order}

    def compact():
        compacted = client.responses.compact(model=responses, input=[{"role": "user", "content": "fixture"}])
        assert compacted.object == "response.compaction" and len(compacted.output) == 1
        assert compacted.output[0].encrypted_content == "opaque_fixture_314159"
        continued = client.responses.create(model=responses, input=compacted.output)
        assert continued.output_text == "fixture-314159"
        return {"compact_id": compacted.id, "continued": True}

    def unauthorized():
        denied = client.with_options(api_key="invalid-synthetic-key")
        for invoke in [
            lambda: denied.chat.completions.create(model=chat, messages=chat_input),
            lambda: denied.responses.create(model=responses, input="denied"),
        ]:
            try:
                invoke()
                raise AssertionError
            except AuthenticationError as err:
                assert err.status_code == 401
        return {"chat": 401, "responses": 401}

    for name, action in [("chat_json", chat_json), ("chat_stream", chat_stream),
                         ("chat_parallel", chat_parallel), ("chat_parallel_stream", chat_parallel_stream),
                         ("responses_json", responses_json),
                         ("responses_stream", responses_stream), ("responses_parallel", responses_parallel),
                         ("responses_parallel_stream", responses_parallel_stream),
                         ("compact", compact), ("unauthorized", unauthorized)]:
        run(name, action)
    client.close()


def anthropic_suite():
    from anthropic import Anthropic, AuthenticationError

    client = Anthropic(api_key=key, base_url=endpoint, max_retries=0, timeout=8)
    model = "claude-sonnet-4-5-20250929"
    history = [{"role": "user", "content": [
        {"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": png}},
        {"type": "text", "text": "LOCAL_ANTHROPIC_TOOL"}]}]
    tool = {"name": "Read", "description": "Read the fixed sample.txt", "input_schema": {
        "type": "object", "properties": {"file_path": {"type": "string"}}, "required": ["file_path"]}}

    def tool_roundtrip():
        args = {"model": model, "max_tokens": 4096, "tools": [tool],
                "thinking": {"type": "enabled", "budget_tokens": 1024}}
        with client.messages.stream(messages=history, **args) as stream:
            response = stream.get_final_message()
        assert response.id == "msg_fixture" and response.stop_reason == "tool_use"
        thinking, call = response.content
        assert thinking.signature == "signature-A" and call.id == "tool_sample" and call.name == "Read"
        # The returned path is never opened. Only the local fixture is read.
        assert call.input == {"file_path": os.path.abspath("sample.txt")}
        with open("sample.txt", encoding="utf-8") as sample:
            text = sample.read().strip()
        reply = client.messages.create(messages=[
            *history, {"role": "assistant", "content": response.content},
            {"role": "user", "content": [{"type": "tool_result", "tool_use_id": call.id, "content": text}]}],
            **args)
        assert reply.stop_reason == "end_turn" and reply.content[0].text == text
        return {"calls": [call.id], "finish": reply.stop_reason, "usage": reply.usage.model_dump(exclude_none=True)}

    def count():
        result = client.messages.count_tokens(model=model, messages=history, tools=[tool])
        assert result.input_tokens == 42
        return {"input_tokens": result.input_tokens}

    def refusal():
        result = client.messages.create(model=model, messages=[{"role": "user", "content": "LOCAL_ANTHROPIC_BLOCK"}],
                                        max_tokens=20)
        assert result.stop_reason == "refusal" and result.content[0].text == "refused"
        return {"stop_reason": result.stop_reason}

    def denied():
        try:
            client.with_options(api_key="invalid-synthetic-key").messages.create(
                model=model, messages=history, max_tokens=10)
            raise AssertionError
        except AuthenticationError as err:
            assert err.status_code == 401
        return {"status": 401}

    run("tool_roundtrip", tool_roundtrip)
    run("count_tokens", count)
    run("refusal", refusal)
    run("unauthorized", denied)
    client.close()


def google_suite():
    from google import genai
    from google.genai import errors, types

    model = "gemini-2.5-flash"
    opts = types.HttpOptions(base_url=endpoint, api_version="v1beta", timeout=8000,
                             retry_options=types.HttpRetryOptions(attempts=1))
    client = genai.Client(api_key=key, http_options=opts)

    def tool_roundtrip():
        image = types.Part.from_bytes(data=base64.b64decode(png), mime_type="image/png")
        first = types.Content(role="user", parts=[types.Part.from_text(text="LOCAL_GEMINI_TOOL"), image])
        config = types.GenerateContentConfig(
            tools=[types.Tool(function_declarations=[types.FunctionDeclaration(
                name="read_sample", description="Read fixture", parameters_json_schema={
                    "type": "object", "properties": {"slot": {"type": "integer"}}})])],
            automatic_function_calling=types.AutomaticFunctionCallingConfig(disable=True))
        answer = client.models.generate_content(model=model, contents=[first], config=config)
        history = answer.candidates[0].content
        part, = history.parts
        assert part.thought_signature == b"signature" and part.function_call.name == "read_sample"
        assert part.function_call.args["slot"] == 1
        result = types.Part.from_function_response(name=part.function_call.name, response={"ok": True})
        chunks = list(client.models.generate_content_stream(
            model=model, contents=[first, history, types.Content(role="user", parts=[result])], config=config))
        assert len(chunks) == 1
        final = chunks[0].candidates[0]
        assert final.content.parts[0].thought_signature == b"signature"
        assert final.content.parts[0].text == "fixture-314159" and final.finish_reason == "STOP"
        return {"finish": final.finish_reason, "usage": chunks[0].usage_metadata.model_dump(exclude_none=True)}

    def blocked():
        answer = client.models.generate_content(model=model, contents="LOCAL_GEMINI_BLOCK")
        assert not answer.candidates and answer.prompt_feedback.block_reason == "SAFETY"
        return {"blocked": "SAFETY"}

    def denied():
        other = genai.Client(api_key="invalid-synthetic-key", http_options=opts)
        try:
            other.models.generate_content(model=model, contents="denied")
            raise AssertionError
        except errors.ClientError as err:
            assert err.code == 401
        finally:
            other.close()
        return {"status": 401}

    run("tool_roundtrip", tool_roundtrip)
    run("blocked", blocked)
    run("unauthorized", denied)
    client.close()


{"openai-python": openai_suite, "anthropic": anthropic_suite, "google-genai": google_suite}[sys.argv[1]]()
raise SystemExit(1 if failed else 0)
