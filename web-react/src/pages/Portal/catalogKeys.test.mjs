import assert from 'node:assert/strict';
import test from 'node:test';
import { modelListDestination, pickerResults } from './catalog.ts';

test('An open picker recovers when a refresh removes the selected type or the final model', () => {
  const types = [{ id: 1 }, { id: 2 }];
  const first = { model_id: 'first', type_id: '1' };
  const second = { model_id: 'second', type_id: 2 };
  const other = { model_id: 'other' };
  const before = pickerResults([first, second], types, '', '2');
  assert.deepEqual(before.filtered, [second]);
  const refreshed = pickerResults([first], types, '', '2');
  assert.equal(refreshed.kind, '');
  assert.deepEqual(refreshed.kinds, []);
  assert.deepEqual(refreshed.filtered, [first]);
  assert.deepEqual(pickerResults([], types, '', '2').filtered, []);
  assert.deepEqual(pickerResults([first, other], types, '', '1').kinds, [types[0]]);
  assert.deepEqual(pickerResults([first, other], types, 'other', '1').filtered, []);
});

test('Picker and home list agree on keyboard jumps across long, empty and single-row lists', () => {
  const models = Array.from({ length: 513 }, (_, i) => ({ model_id: 'm-' + i, type_id: 1 + (i % 2) }));
  const result = pickerResults(models, [{ id: 1 }, { id: 2 }], 'm-51', '1');
  assert.deepEqual(result.filtered.map(item => item.model_id), ['m-510', 'm-512']);
  assert.equal(result.counts.get('2'), 2);
  assert.equal(modelListDestination('End', 0, 513, 7), 512);
  assert.equal(modelListDestination('PageUp', 512, 513, 7), 505);
  assert.equal(modelListDestination('PageDown', 510, 513, 7), 512);
  assert.equal(modelListDestination('Home', 505, 513, 7), 0);
  assert.equal(modelListDestination('ArrowDown', 0, 1, 5), 0);
  assert.equal(modelListDestination('ArrowUp', 0, 1, 5), 0);
  assert.equal(modelListDestination('Enter', 0, 5, 2), undefined);
  assert.equal(modelListDestination('End', 0, 0, 2), undefined);
});
