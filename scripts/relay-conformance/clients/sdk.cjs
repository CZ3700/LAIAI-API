"use strict";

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

const scenarios = {
  async chat_json() {
    const result = await client.chat.completions.create({ model: chat, messages, response_format: chatFormat });
    assert.equal(result.id, "chatcmpl_fixture");
    assert.equal(result.model, chat);
    assert.equal(result.choices[0].finish_reason, "stop");
    assert.equal(result.usage.total_tokens, 20);
    check(result.choices[0].message.content);
    return { id: result.id, usage: result.usage };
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
    const calls = message.tool_calls;
    assert.deepEqual(calls.map(c => [c.id, c.function.name, JSON.parse(c.function.arguments)]),
      [["c1", "read_sample", { slot: 1 }], ["c2", "read_sample", { slot: 2 }]]);
    const outputs = calls.slice().reverse().map(c => ({ role: "tool", tool_call_id: c.id, content: c.id }));
    const follow = await client.chat.completions.create({
      model: chat, messages: [...messages, message, ...outputs], response_format: chatFormat,
    });
    check(follow.choices[0].message.content);
    return { calls: ["c1", "c2"], results: ["c2", "c1"] };
  },
  async responses_json() {
    const answer = await client.responses.create({ model: responses, input: "LOCAL_SDK", text });
    assert.equal(answer.id, "resp_sdk");
    assert.equal(answer.model, responses);
    assert.equal(answer.status, "completed");
    assert.equal(answer.usage.total_tokens, 40);
    check(answer.output_text);
    return { id: answer.id, usage: answer.usage };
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
    const calls = result.output;
    assert.deepEqual(calls.map(c => [c.call_id, c.name, JSON.parse(c.arguments)]),
      [["c1", "read_sample", { slot: 1 }], ["c2", "read_sample", { slot: 2 }]]);
    const outputs = calls.slice().reverse().map(c => ({
      type: "function_call_output", call_id: c.call_id, output: c.call_id,
    }));
    check((await client.responses.create({ model: responses, input: [...calls, ...outputs], text })).output_text);
    return { calls: ["c1", "c2"], results: ["c2", "c1"] };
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
    try {
      const result = await action();
      console.log(JSON.stringify({ scenario, passed: true, result }));
    } catch (err) {
      console.log(JSON.stringify({ scenario, passed: false, error: err.name, status: err.status }));
      process.exitCode = 1;
    }
  }
})();
