import { test } from 'node:test';
import assert from 'node:assert/strict';
import { catalogueSections } from './catalogueSections.ts';

const providers = [{ id: 1, name: 'A' }, { id: 2, name: 'B' }];
const types = [{ id: 3, name: 'Text' }, { id: 4, name: 'Video' }, { id: 5, name: 'Image' }];
const items = [
  { provider_id: 1, type_id: 5, name: 'Image 1' },
  { provider_id: 1, type_id: '4', name: 'Video 2' },
  { provider_id: '1', type_id: 4, name: 'Video 1' },
  { provider_id: 2, type_id: 3, name: 'Text 1' },
];
const layout = (models = items, limit = 30, sort = 'popular', type = null) =>
  catalogueSections(models, providers, types, sort, type, limit);
const shown = sections => sections.flatMap(section => section.groups.flatMap(g => g.items.map(m => m.name)));

test('recommended view uses admin brand and type order, preserving rank inside each category', () => {
  const sections = layout();
  assert.deepEqual(sections.map(s => [s.brand.name, s.total]), [['A', 3], ['B', 1]]);
  assert.deepEqual(sections[0].groups.map(g => g.type.name), ['Video', 'Image']);
  assert.deepEqual(shown(sections), ['Video 2', 'Video 1', 'Image 1', 'Text 1']);
  assert.equal(items[0].name, 'Image 1');
});

test('batch cut keeps full totals and shortcuts, without empty headings or duplicate rows', () => {
  const first = layout(items, 1);
  assert.equal(first.length, 1);
  assert.equal(first[0].total, 3);
  assert.deepEqual(first[0].categories.map(c => [c.type.id, c.total]), [[4, 2], [5, 1]]);
  assert.equal(first[0].groups.length, 1);
  assert.equal(first[0].groups[0].total, 2);
  for (let i = 0; i <= items.length; i++) assert.deepEqual(shown(layout(items, i)), shown(layout()).slice(0, i));
});

test('a type filter suppresses nested headings and other sorts group by category only', () => {
  const videos = layout(items.slice(1, 3), 30, 'popular', 4);
  assert.equal(videos[0].groups[0].type, null);
  assert.equal(videos[0].brand.name, 'A');
  for (const sort of ['newest', 'name']) {
    const sections = layout(items, 30, sort);
    assert.deepEqual(sections.map(s => s.type.name), ['Text', 'Video', 'Image']);
    assert.ok(sections.every(s => !s.brand && !s.groups[0].type));
  }
});

test('incomplete metadata falls back to visible names and preserves unclassified rows', () => {
  const list = [
    { name: 'four', provider_id: 7, provider_name: 'New' },
    { name: 'one', provider_id: 7, provider_name: 'New', type_name: 'Other' },
    { name: 'two', provider_id: 7, provider_name: 'New', type_name: 'IMAGE' },
    { name: 'three', provider_id: 7, provider_name: 'New', variants: [{ type_id: 4 }] },
  ];
  const [section] = layout(list);
  assert.equal(section.brand.name, 'New');
  assert.deepEqual(shown([section]), ['three', 'two', 'one', 'four']);
  assert.equal(section.groups[0].type.id, 4);
  assert.equal(section.groups[2].type.id, null);
  assert.equal(section.groups[3].type.name, '');
});
