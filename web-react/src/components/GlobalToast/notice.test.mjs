import assert from 'node:assert/strict';
import test from 'node:test';
import { createNotice } from './notice.ts';

test('a fast success replaces its own pending status and an old timeout cannot erase it', () => {
  const events = [];
  const notice = createNotice(item => events.push(item?.title));
  const first = notice.show({ type: 'info', key: 'save', title: 'Saving…', duration: 0 });
  const done = notice.show({ type: 'success', key: 'save', title: 'Saved' });
  notice.close(first);
  assert.deepEqual(events, ['Saving…', 'Saved']);
  notice.close(done);
  assert.deepEqual(events, ['Saving…', 'Saved', undefined]);
});

test('dismissed feedback never resurfaces after another action', () => {
  const events = [];
  const notice = createNotice(item => events.push(item?.title));
  notice.show({ type: 'info', key: 'a', title: 'First' });
  notice.show({ type: 'error', key: 'b', title: 'Second' });
  notice.destroy('a');
  assert.equal(events.at(-1), 'Second');
  notice.destroy('b');
  assert.deepEqual(events, ['First', 'Second', undefined]);
});

test('repeated messages share a live notice and all close callbacks run once', () => {
  const events = [];
  let completed = 0;
  const notice = createNotice(item => events.push(item?.title));
  const opts = { type: 'warning', title: 'Retry', onClose: () => completed++ };
  const first = notice.show(opts);
  assert.equal(notice.show(opts), first);
  assert.equal(completed, 0);
  notice.destroy();
  notice.close(first);
  assert.equal(completed, 2);
  assert.deepEqual(events, ['Retry', undefined]);
  assert.notEqual(notice.show(opts), first);
});

test('a key or a duration change does not deduplicate independent actions', () => {
  const notice = createNotice(() => {});
  const a = { type: 'info', title: 'Working', key: 'a', duration: 0 };
  assert.notEqual(notice.show(a), notice.show({ ...a, key: 'b' }));
  assert.notEqual(notice.show(a), notice.show({ ...a, duration: 1000 }));
});
