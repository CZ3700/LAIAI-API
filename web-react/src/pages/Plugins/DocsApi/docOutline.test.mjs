import test from 'node:test';
import assert from 'node:assert/strict';
import { docOutline } from './docOutline.ts';

const guide = { id: 3, title: '接入指南', slug: 'quickstart', children: [] };
const section = { id: 2, title: '新手', children: [guide, { id: 4, title: '常见问题', children: [] }] };
const docs = [{ id: 1, title: '指南', default_expanded: true, children: [section] }];

test('The initial manager outline honors expanded directories and handles an empty tree', () => {
  assert.deepEqual(docOutline([], ''), { tree: [], open: [] });
  assert.deepEqual(docOutline(docs, ''), { tree: docs, open: ['1'] });
});

test('Searching the outline reveals every matching descendant, including slug matches', () => {
  const original = structuredClone(docs);
  for (const search of ['接入', '  QuickStart  ']) {
    const { tree, open } = docOutline(docs, search);
    assert.deepEqual(new Set(open), new Set(['1', '2']));
    assert.deepEqual(tree[0].children[0].children, [guide]);
  }
  assert.deepEqual(docOutline(docs, 'not present'), { tree: [], open: [] });
  assert.deepEqual(docs, original);
});
