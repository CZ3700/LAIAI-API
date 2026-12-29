import assert from 'node:assert/strict';
import test from 'node:test';
import { scanMappings, RouteChangedError } from './mappingReport.ts';

const initial = { revision: 17, scanned: 100, next_after: 115, conflicts: [] };
const subset = [
  { channel_id: 122, config_id: 5, models: ['alpha'] },
  { channel_id: 122, config_id: 9, models: ['beta', 'gamma'] },
];

test('mapping checks follow channel cursors through empty pages and retain every affected target', async () => {
  const cursors = [];
  const result = await scanMappings(async after => {
    cursors.push(after);
    return after ? { ...initial, scanned: 1, next_after: 0, conflicts: subset } : initial;
  }, new AbortController().signal);
  assert.deepEqual(cursors, [0, 115]);
  assert.equal(result.scanned, 101);
  assert.deepEqual(result.conflicts, subset);
});

test('a changed route revision or a broken cursor never produces a clean report', async () => {
  const { signal } = new AbortController();
  await assert.rejects(scanMappings(async after => after ? { ...initial, revision: 18, next_after: 0 } : initial, signal),
    RouteChangedError);
  await assert.rejects(scanMappings(async () => initial, signal), /cursor/);
  for (const page of [{}, { ...initial, scanned: 0 }, { ...initial, next_after: 0, conflicts: [{}] }]) {
    await assert.rejects(scanMappings(async () => page, signal));
  }
});

test('closing a check mid-request stops subsequent pages', async () => {
  const controller = new AbortController();
  let calls = 0;
  await assert.rejects(scanMappings(async () => {
    calls++;
    controller.abort();
    return initial;
  }, controller.signal), { name: 'AbortError' });
  assert.equal(calls, 1);
});
