"use strict";

const { statSync } = require("node:fs");
const traceOffset = () => statSync(process.env.FIXTURE_TRACE).size;
const assert = require("node:assert/strict");
const local = require("node:module").createRequire(process.env.FIXTURE_JS_PACKAGE);
const OpenAI = local("openai").default;
const Ajv = local("ajv");
const endpoint = process.env.FIXTURE_URL;
assert.match(endpoint, /^http:\/\/127\.0\.0\.1:[0-9]{1,5}$/);
const settings = {
  baseURL: endpoint + "/v1", apiKey: process.env.FIXTURE_TOKEN, maxRetries: 0, timeout: 8000,
};
const client = new OpenAI(settings);
const chat = "gpt-4o";
const responses = "gpt-4o-mini";
const messages = [{ role: "user", content: "LOCAL_SDK" }];
const schema = {
  type: "object", properties: { ok: { type: "boolean" } }, required: ["ok"], additionalProperties: false,
};
const strict = { name: "receipt", strict: true, schema };
const chatFormat = { type: "json_schema", json_schema: strict };
const text = { format: { type: "json_schema", ...strict } };
const tool = {
  name: "read_sample", strict: true,
  parameters: {
    type: "object", properties: { slot: { type: "integer" } }, required: ["slot"], additionalProperties: false,
  },
};
const validate = new Ajv().compile(schema);

function check(value) {
  assert.equal(validate(JSON.parse(value)), true);
  assert.equal(value, '{"ok":true}');
}

async function chatFollow(message) {
  const calls = message.tool_calls;
  assert.deepEqual(calls.map(c => [c.id, c.function.name, JSON.parse(c.function.arguments)]),
    [["c1", "read_sample", { slot: 1 }], ["c2", "read_sample", { slot: 2 }]]);
  const outputs = calls.slice().reverse().map(c => ({ role: "tool", tool_call_id: c.id, content: c.id }));
  const follow = await client.chat.completions.create({
    model: chat, messages: [...messages, message, ...outputs], response_format: chatFormat,
  });
  assert.equal(follow.choices[0].finish_reason, "stop");
  check(follow.choices[0].message.content);
  return { calls: ["c1", "c2"], results: ["c2", "c1"], finish: "stop" };
}

async function responsesFollow(calls) {
  assert.deepEqual(calls.map(c => [c.call_id, c.name, JSON.parse(c.arguments)]),
    [["c1", "read_sample", { slot: 1 }], ["c2", "read_sample", { slot: 2 }]]);
  const outputs = calls.slice().reverse().map(c => ({
    type: "function_call_output", call_id: c.call_id, output: c.call_id,
  }));
  const follow = await client.responses.create({ model: responses, input: [...calls, ...outputs], text });
  assert.equal(follow.status, "completed");
  check(follow.output_text);
  return { calls: ["c1", "c2"], results: ["c2", "c1"], finish: "completed" };
}

const scenarios = {
  async chat_json() {
    const result = await client.chat.completions.create({ model: chat, messages, response_format: chatFormat });
    assert.equal(result.id, "chatcmpl_fixture");
    assert.equal(result.model, chat);
    assert.equal(result.choices[0].finish_reason, "stop");
    assert.equal(result.usage.total_tokens, 20);
    check(result.choices[0].message.content);
    return { id: result.id, finish: "stop", usage: result.usage };
  },
  async chat_stream() {
    const chunks = await client.chat.completions.create({
      model: chat, messages, response_format: chatFormat, stream: true, stream_options: { include_usage: true },
    });
    let output = "";
    const order = [];
    for await (const chunk of chunks) {
      assert.equal(chunk.id, "chatcmpl_fixture");
      assert.equal(chunk.model, chat);
      for (const choice of chunk.choices) {
        if (choice.delta.content) { order.push("delta"); output += choice.delta.content; }
        if (choice.finish_reason) order.push(choice.finish_reason);
      }
      if (chunk.usage) { assert.equal(chunk.usage.total_tokens, 20); order.push("usage"); }
    }
    check(output);
    assert.deepEqual(order, ["delta", "stop", "usage"]);
    return { events: order, id: "chatcmpl_fixture" };
  },
  async chat_parallel() {
    const result = await client.chat.completions.create({
      model: chat, messages, tools: [{ type: "function", function: tool }], parallel_tool_calls: true,
    });
    const message = result.choices[0].message;
    assert.equal(result.choices[0].finish_reason, "tool_calls");
    return chatFollow(message);
  },
  async chat_parallel_stream() {
    const chunks = await client.chat.completions.create({
      model: chat, messages, tools: [{ type: "function", function: tool }], parallel_tool_calls: true,
      stream: true, stream_options: { include_usage: true },
    });
    const calls = [], fragments = [], finished = [], usage = [];
    for await (const chunk of chunks) {
      assert.equal(chunk.id, "chatcmpl_fixture");
      assert.equal(chunk.model, chat);
      if (chunk.usage) usage.push(chunk.usage.total_tokens);
      for (const choice of chunk.choices) {
        assert.equal(choice.index, 0);
        assert.equal(finished.length, 0);
        for (const part of choice.delta.tool_calls || []) {
          const i = part.index;
          fragments.push(i);
          if (!calls[i]) {
            assert.equal(part.id, "c" + (i + 1));
            assert.equal(part.type, "function");
            assert.equal(part.function.name, "read_sample");
            calls[i] = { id: part.id, type: part.type, function: { name: part.function.name, arguments: "" } };
          }
          if (part.id != null) assert.equal(part.id, calls[i].id);
          if (part.function.name != null) assert.equal(part.function.name, calls[i].function.name);
          calls[i].function.arguments += part.function.arguments;
        }
        if (choice.finish_reason) finished.push(choice.finish_reason);
      }
    }
    assert.deepEqual(fragments, [0, 1, 0, 1]);
    assert.deepEqual(finished, ["tool_calls"]);
    assert.deepEqual(usage, [20]);
    const result = await chatFollow({ role: "assistant", tool_calls: calls });
    return { ...result, fragments };
  },
  async responses_json() {
    const answer = await client.responses.create({ model: responses, input: "LOCAL_SDK", text });
    assert.equal(answer.id, "resp_sdk");
    assert.equal(answer.model, responses);
    assert.equal(answer.status, "completed");
    assert.equal(answer.usage.total_tokens, 40);
    check(answer.output_text);
    return { id: answer.id, finish: answer.status, usage: answer.usage };
  },
  async responses_stream() {
    const stream = await client.responses.create({ model: responses, input: "LOCAL_SDK", text, stream: true });
    const events = [];
    let output = "";
    for await (const event of stream) {
      events.push(event.type);
      if (event.type === "response.output_text.delta") output += event.delta;
      if (event.type === "response.created" || event.type === "response.completed") {
        assert.equal(event.response.id, "resp_sdk");
      }
      if (event.type === "response.completed") assert.equal(event.response.usage.total_tokens, 40);
    }
    assert.deepEqual(events, ["response.created", "response.output_item.added", "response.content_part.added",
      "response.output_text.delta", "response.output_text.done", "response.content_part.done",
      "response.output_item.done", "response.completed"]);
    check(output);
    return { events, id: "resp_sdk" };
  },
  async responses_parallel() {
    const result = await client.responses.create({
      model: responses, input: "LOCAL_SDK", tools: [{ type: "function", ...tool }], parallel_tool_calls: true,
    });
    assert.equal(result.status, "completed");
    return responsesFollow(result.output);
  },
  async responses_parallel_stream() {
    const stream = await client.responses.create({
      model: responses, input: "LOCAL_SDK", tools: [{ type: "function", ...tool }],
      parallel_tool_calls: true, stream: true,
    });
    const events = [];
    for await (const event of stream) {
      assert.equal(event.sequence_number, events.length);
      events.push(event);
    }
    assert.equal(events[0].type, "response.created");
    assert.equal(events[0].response.id, "resp_tools");
    assert.equal(events.at(-1).type, "response.completed");
    const final = events.at(-1).response;
    assert.equal(final.status, "completed");
    assert.equal(final.id, "resp_tools");
    assert.equal(final.usage.total_tokens, 40);
    const args = [], fragments = [], done = [], closed = [];
    for (const e of events.slice(1, -1)) {
      const i = e.output_index;
      if (e.type === "response.output_item.added") {
        assert.equal(args[i], undefined);
        assert.equal(e.item.id, "fc_c" + (i + 1));
        assert.equal(e.item.call_id, "c" + (i + 1));
        assert.equal(e.item.name, "read_sample");
        assert.equal(e.item.arguments, "");
        args[i] = "";
      } else if (e.type === "response.function_call_arguments.delta") {
        assert.equal(e.item_id, "fc_c" + (i + 1));
        assert.equal(done.includes(i), false);
        args[i] += e.delta;
        fragments.push(i);
      } else if (e.type === "response.function_call_arguments.done") {
        assert.equal(e.item_id, "fc_c" + (i + 1));
        assert.equal(e.arguments, args[i]);
        done.push(i);
      } else {
        assert.equal(e.type, "response.output_item.done");
        assert.ok(done.includes(i));
        assert.deepEqual(e.item, final.output[i]);
        assert.equal(e.item.arguments, args[i]);
        closed.push(i);
      }
    }
    assert.deepEqual(fragments, [0, 1, 0, 1]);
    assert.deepEqual(done, [1, 0]);
    assert.deepEqual(closed, done);
    return { ...await responsesFollow(final.output), fragments };
  },
  async compact() {
    const window = await client.responses.compact({ model: responses, input: [{ role: "user", content: "fixture" }] });
    assert.equal(window.object, "response.compaction");
    assert.equal(window.output[0].encrypted_content, "opaque_fixture_314159");
    const next = await client.responses.create({ model: responses, input: window.output });
    assert.equal(next.output_text, "fixture-314159");
    return { compact_id: window.id, continued: true };
  },
  async unauthorized() {
    const denied = new OpenAI({ ...settings, apiKey: "invalid-synthetic-key" });
    await assert.rejects(async () => await denied.chat.completions.create({ model: chat, messages }), { status: 401 });
    await assert.rejects(async () => await denied.responses.create({ model: responses, input: "denied" }), { status: 401 });
    return { chat: 401, responses: 401 };
  },
};

(async function main() {
  for (const [scenario, action] of Object.entries(scenarios)) {
    const start = traceOffset();
    try {
      const result = await action();
      console.log(JSON.stringify({ scenario, passed: true, result, wire_offset: [start, traceOffset()] }));
    } catch (err) {
      console.log(JSON.stringify({ scenario, passed: false, error: err.name, status: err.status, wire_offset: [start, traceOffset()] }));
      process.exitCode = 1;
    }
  }
})();
