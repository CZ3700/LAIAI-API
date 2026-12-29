import test from 'node:test';
import assert from 'node:assert/strict';
import { docExamples, headingId } from './docExamples.ts';

test('keeps exact request and response text with their original headings', () => {
  const data = ['## **Request**','~~~bash','curl "$URL" \\', ' -d \'{"a":1}\'', '~~~',
    '## Response', '```json', '{"value":"==="}', '```'];
  const samples = docExamples(data.join('\r\n'));
  assert.deepEqual(samples.map(s => [s.language, s.heading, s.line]), [['cURL','Request',2],['JSON','Response',7]]);
  assert.equal(samples[0].code, data.slice(2,4).join('\n'));
  assert.equal(samples[1].source, data.slice(6).join('\n'));
});

test('leaves custom tabs, plain text and incomplete snippets inline', () => {
  assert.deepEqual(docExamples(':::tabs\n=== JS\n~~~js\na === b\n~~~\n:::'), []);
  assert.deepEqual(docExamples('~~~\nplain\n~~~\n~~~py\nprint(42)'), []);
});

test('language-specific anchors remain addressable', () => {
  for (const title of ['เริ่มต้น','가이드','はじめに','đầu','認證','简体','ação','autorización']) {
    assert.equal(headingId(title), title);
  }
});
