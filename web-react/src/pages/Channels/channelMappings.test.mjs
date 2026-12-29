import assert from 'node:assert/strict';
import test from 'node:test';
import { rekeyMappingToSelection, rekeyMappingToModelId } from './channelMappings.ts';

const models = [{ mid: 'm1', model_id: 'alpha' }, { mid: 'm2', model_id: 'bravo' }];
const roundTrip = (saved, selected = ['m1'], catalog = models) =>
  rekeyMappingToModelId(rekeyMappingToSelection(saved, selected, catalog), catalog, selected);

test('a single relay pattern is never renamed to the only selected model', () => {
  for (const pattern of ['*', 'a*', 're:^a', 're[3]:^al']) {
    assert.deepEqual(roundTrip({ [pattern]: 'shared' }), { [pattern]: 'shared' });
    const perTarget = { [pattern]: { 5: 'shared-5', 9: 'shared-9' } };
    assert.deepEqual(roundTrip(perTarget), perTarget);
  }
});

test('an unrelated edit preserves other catalog aliases, unlisted ids and patterns', () => {
  const saved = { alpha: 'a', bravo: 'b', 're:^a': 'ab', 'unlisted-v1': 'c' };
  assert.deepEqual(roundTrip(saved), saved);
  assert.deepEqual(roundTrip(saved, [], []), saved);
  assert.deepEqual(roundTrip({ 'old-v1': 'custom' }, ['missing'], []), { 'old-v1': 'custom' });
});

test('the current selection retains exact aliases as request ids change', () => {
  const draft = rekeyMappingToSelection({ alpha: 'pinned', 'a*': 'shared' }, ['m1'], models);
  assert.deepEqual(draft, { m1: 'pinned', 'a*': 'shared' });
  assert.deepEqual(rekeyMappingToModelId(draft, [{ mid: 'm1', model_id: 'alpha-v2' }], ['m1']),
    { 'alpha-v2': 'pinned', 'a*': 'shared' });
  assert.deepEqual(roundTrip({ m1: 'pinned' }), { alpha: 'pinned' });
  assert.deepEqual(roundTrip({ 'old-alpha': 'renamed' }), { alpha: 'renamed' });
});

test('adding an already mapped model shows its saved alias without renaming unrelated ids', () => {
  assert.deepEqual(rekeyMappingToSelection({ bravo: 'b' }, ['m1', 'm2'], models, 'change'), { m2: 'b' });
  assert.deepEqual(rekeyMappingToSelection({ old: 'legacy' }, ['m1'], models, 'change'), { old: 'legacy' });
});
