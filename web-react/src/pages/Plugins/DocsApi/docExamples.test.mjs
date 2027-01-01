import test from 'node:test';
import assert from 'node:assert/strict';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import ReactMarkdown from 'react-markdown';
import remarkGfm from 'remark-gfm';
import { buildOutline, hasMarkdownTitle, headingId, parseMarkdownBlocks, parseTabs } from './docExamples.ts';

const fence = '```';
function render(text) {
  return parseMarkdownBlocks(text).map(({ content }) =>
    renderToStaticMarkup(createElement(ReactMarkdown, { remarkPlugins: [remarkGfm] }, content))).join('');
}

test('document order stays intact for headings, examples, tables and responses', () => {
  const lines = ['## Request', '~~~bash', 'curl "$URL" \\', ' -d \'{"a":1}\'', '~~~',
    '| name | type |', '| ---- | ---- |', '| model | string |',
    '## Response', fence + 'json', '{"value":"==="}', fence];
  const markup = render(lines.join('\r\n'));
  assert.deepEqual(markup.match(/<(?:h2|pre|table)>/g), ['<h2>', '<pre>', '<table>', '<h2>', '<pre>']);
  assert.match(markup, /curl &quot;\$URL&quot;/);
  assert.match(markup, /&quot;===&quot;/);
});

test('indented list fences with flush-left examples do not swallow the next list items', () => {
  const lines = ['1. **Auth**', '   ' + fence + 'http', 'Authorization: Bearer EXAMPLE', fence,
    '', '2. **Other**', '   ' + fence + 'json', '{', '  "field": 1', '}', fence, '',
    '3. **Already valid**', '   ' + fence + 'text', '   ok', '   ' + fence];
  const markup = render(lines.join('\n'));
  assert.equal(markup.match(/<li>/g)?.length, 3);
  assert.equal(markup.match(/<pre>/g)?.length, 3);
  assert.match(markup, /http">Authorization: Bearer EXAMPLE\n<\/code>/);
  assert.match(markup, /json">\{\n  &quot;field&quot;: 1\n\}\n<\/code>/);
  assert.match(markup, /text">ok\n<\/code>/);
  assert.doesNotMatch(markup, /\*\*|```/);
});

test('custom containers and tab separators inside a code fence remain literal', () => {
  const content = [':::tabs', '=== JavaScript', '~~~~js', 'a === b', '=== literal', ':::steps', '~~~', '~~~~',
    '=== Python', '~~~py', 'print(42)', '~~~', ':::', ':::steps', '## Next', ':::'].join('\n');
  const blocks = parseMarkdownBlocks(content);
  assert.deepEqual(blocks.map(x => x.type), ['tabs', 'steps']);
  assert.deepEqual(parseTabs(blocks[0].content), [
    { title: 'JavaScript', content: '~~~~js\na === b\n=== literal\n:::steps\n~~~\n~~~~' },
    { title: 'Python', content: '~~~py\nprint(42)\n~~~' },
  ]);
  assert.equal(parseMarkdownBlocks('~~~py\nprint(42)')[0].content, '~~~py\nprint(42)');
});

test('language-specific anchors remain addressable', () => {
  for (const title of ['เริ่มต้น','가이드','はじめに','đầu','認證','简体','ação','autorización']) {
    assert.equal(headingId(title), title);
  }
});

test('outline keeps parameter names intact and targets each repeated heading separately', () => {
  const headings = [
    ['H2', '1. 接口与模型配置'],
    ['H3', '返回 response_format 和 b64_json'],
    ['H2', '1. 接口与模型配置'],
    ['H3', '图层拆分（layer_decomposition）'],
    ['H3', '1. 接口与模型配置-2'],
    ['H2', '?!'],
  ].map(([tagName, textContent]) => ({ tagName, textContent }));
  const outline = buildOutline(headings);
  assert.deepEqual(outline.map(item => item.anchor), [
    '1-接口与模型配置', '返回-response_format-和-b64_json', '1-接口与模型配置-2',
    '图层拆分layer_decomposition', '1-接口与模型配置-2-2', 'section',
  ]);
  assert.deepEqual(outline.map(item => item.level), [2, 3, 2, 3, 3, 2]);
  assert.equal(outline[1].text, headings[1].textContent);
});

test('a shell comment in a code block never hides the article title', () => {
  const example = ['~~~~bash', '# example', '~~~', '# another', '~~~~'].join('\n');
  assert.equal(hasMarkdownTitle(example), false);
  assert.equal(hasMarkdownTitle(example + '\n# Getting started'), true);
});
