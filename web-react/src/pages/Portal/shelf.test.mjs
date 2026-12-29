import test from 'node:test';
import assert from 'node:assert/strict';
import { directoryFor, filterShelf, shelvesFor, selectedShelf, plateFor } from './shelf.ts';

const types = [{id: 8, name: '图像'}, {id: 7, name_en: 'Chat'}, {id: 2, name: '视频'}];
const first = {model_id:'alpha', type_id:7, provider_id:1};
const second = {model_id:'alpha-mini', type_id:'7', provider_id:1};
const image = {model_id:'A+V3', type_id:'8', provider_id:1};
const other = {model_id:'another', type_id:7, provider_id:3};
const custom = {model_id:'xyz', type_id:10};
const models = [first, second, image, other, custom];

test('An empty catalog has no illustrated types, menus or active model', () => {
  const empty = shelvesFor([], types);
  assert.deepEqual(empty.categories, []);
  assert.equal(selectedShelf(empty, 7, 'alpha').model, undefined);
});

test('Filter only published categories, keep all exact variants and every unclassified model', () => {
  const items = shelvesFor(models, types);
  assert.deepEqual(items.categories.map(c => [c.type.id, c.items.length]), [[8,1],[7,3]]);
  assert.deepEqual(selectedShelf(items, 7, '').items, [first,other,second]);
  assert.deepEqual(new Set(items.all), new Set(models));
  assert.equal(selectedShelf(items, 8, 'alpha').model, image);
  assert.equal(selectedShelf(items, null, 'A+V3').model, image);
  assert.equal(selectedShelf(items, null, 'a+v3').model, first);
  assert.equal(selectedShelf(items, null, 'xyz').model, custom);
});

test('A catalog refresh discards removed types and IDs without reusing a stale route', () => {
  const fresh = shelvesFor([second], types);
  const selection = selectedShelf(fresh, 8, 'A+V3');
  assert.equal(selection.model, second);
  assert.equal(selection.type, null);
  assert.deepEqual(fresh.categories.map(c=>c.type.id), [7]);
});

test('The cover stays consistent across the all-models view, section and menu', () => {
  const shelf = shelvesFor(models, types);
  assert.equal(shelf.plates.get(image.model_id), plateFor(types[0],0));
  assert.equal(shelf.plates.get(first.model_id), plateFor(types[1],0));
  assert.equal(plateFor({ id: 7, name: '文本' }, 0), plateFor(types[1], 0));
  assert.notEqual(shelf.plates.get(first.model_id), shelf.plates.get(other.model_id));
  assert.ok(shelf.plates.has(custom.model_id));
});

test('inline filters keep every type visible, preserve the artwork and pass the same query to pricing', () => {
  const shelf = shelvesFor(models, types);
  const results = filterShelf(shelf, 'ALPHA');
  assert.deepEqual(results.all, [first, second]);
  assert.deepEqual(results.categories.map(c => c.items.length), [0, 2]);
  assert.equal(results.plates, shelf.plates);
  assert.equal(selectedShelf(results, 8, '').model, undefined);
  assert.equal(selectedShelf(results, null, 'alpha-mini').model, second);
  assert.equal(filterShelf(shelf, '  '), shelf);
  assert.deepEqual(filterShelf(shelf, 'A+V3').all, [image]);
  assert.deepEqual(filterShelf(shelf, 'other-model').all, []);
  assert.equal(directoryFor(), '/home/models?tab=models');
  const link = new URL(directoryFor(types[0], ' A+V3 & B '), 'https://example.org');
  assert.equal(link.searchParams.get('type'), '8');
  assert.equal(link.searchParams.get('q'), 'A+V3 & B');
});
