import assert from 'node:assert/strict';
import test from 'node:test';
import { createDraftWriter } from './draftWriter.ts';

test('in-flight save cannot clear later edits, coalesces intermediate snapshots', async () => {
  const first = Promise.withResolvers();
  const sent = [], states = [];
  const writer = createDraftWriter(async draft => { sent.push(draft); if (draft === 'A') await first.promise; }, state => states.push(state));
  writer.set('A');
  const pending = writer.flush();
  writer.set('B');
  writer.set('C');
  const next = writer.flush();
  assert(writer.isDirty());
  assert.deepEqual(sent, ['A']);
  first.resolve();
  assert(await pending && await next);
  assert.deepEqual(sent, ['A', 'C']);
  assert.deepEqual(states.filter(s => s === 'saved'), ['saved']);
  assert(!writer.isDirty());
});

test('failed updates remain dirty for retry, retry sends newest version', async () => {
  const sent = [], states = [];
  const writer = createDraftWriter(async value => { sent.push(value); if (sent.length === 1) throw new Error('offline'); }, state => states.push(state));
  writer.set(1);
  assert(!(await writer.flush()));
  assert.equal(states.at(-1), 'error');
  assert(writer.isDirty());
  writer.set(2);
  assert(await writer.flush());
  assert.deepEqual(sent, [1, 2]);
  assert.equal(states.at(-1), 'saved');
});

test('a draft queued as the previous write settles is included in the navigation flush', async () => {
  const sent = [];
  let navigation;
  const writer = createDraftWriter(async value => sent.push(value), state => {
    if (state === 'saved' && sent.length === 1) {
      writer.set(2);
      navigation = writer.flush();
    }
  });
  writer.set(1);
  await writer.flush();
  assert(await navigation);
  assert.deepEqual(sent, [1, 2]);
  assert.equal(writer.isDirty(), false);
});

test('navigation from different surfaces shares one leave decision and ignores stale cleanup', async () => {
  const { guardStudioDraft, flushStudioDraft } = await import('./draftWriter.ts');
  const releaseOld = guardStudioDraft(async () => true);
  let prompts = 0;
  const gate = Promise.withResolvers();
  const release = guardStudioDraft(() => { prompts++; return gate.promise; });
  releaseOld();
  const first = flushStudioDraft();
  const second = flushStudioDraft();
  gate.resolve(false);
  assert.deepEqual(await Promise.all([first,second]), [false,false]);
  assert.equal(prompts, 1);
  release();
  assert.equal(await flushStudioDraft(), true);
});
