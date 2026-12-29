import assert from 'node:assert/strict';
import test from 'node:test';
import {
  readLimits, limitPatch, validLimit, selectRules, setAlias, setTargetAlias,
} from './channelRuntime.ts';

const initial = {
  max_concurrent_streams: '15', first_byte_timeout: '1m30s', first_byte_timeout_seconds: 10,
  stream_chunk_idle_seconds: 1.75, stream_max_duration: 480, res_model_mapping: { x: 'y' },
  context_windows: { a: 3 }, tos_storage_enabled: false,
};

test('read aliases in relay priority order, without re-submitting hidden or unchanged fields', () => {
  const draft = readLimits(initial);
  assert.deepEqual(draft, { max_concurrent: '15', first_byte_timeout: '1m30s',
    stream_chunk_idle_timeout: '1.75', stream_max_duration: '480' });
  assert.deepEqual(limitPatch(initial, draft), {});
  assert.deepEqual(limitPatch(initial, {}), {});
  assert.deepEqual(limitPatch({}, readLimits({})), {});
});

test('only a deliberate change writes a key, clearing all aliases restores platform defaults', () => {
  const config = { ...initial, concurrency_limit: '3' };
  const change = limitPatch(config, { max_concurrent: '21', first_byte_timeout: '', stream_chunk_idle_timeout: '0.5' });
  assert.deepEqual(change, {
    max_concurrent: 21, max_concurrent_streams: null, concurrency_limit: null,
    first_byte_timeout: null, first_byte_timeout_seconds: null,
    stream_chunk_idle_timeout: '0.5s', stream_chunk_idle_seconds: null,
  });
  assert.deepEqual(limitPatch({}, { stream_max_duration: '1h30m' }), { stream_max_duration: '1h30m' });
  assert.deepEqual(limitPatch({ stream_chunk_idle_timeout: '1ms' }, { stream_chunk_idle_timeout: '  ' }),
    { stream_chunk_idle_timeout: null });
});

test('limits accept positive time and integer concurrency only, without rounding to zero', () => {
  const duration = value => validLimit('first_byte_timeout', value);
  for (const good of ['', '  ', '7', '0.004', '1m45s', '250ms', '6h', '0.5s', '1.000000001']) assert.ok(duration(good), good);
  for (const bad of ['1e4', 'NaN', '5 days', '12:05', '2.3m3', '-1s', '0s', '0', '0.0000000001', '999999999999s', '1.5.3s']) assert.ok(!duration(bad), bad);
  for (const bad of ['1s','0','1.5','-4','1e3','2345678901234567899']) assert.ok(!validLimit('max_concurrent', bad), bad);
  assert.ok(validLimit('max_concurrent','2'));
  assert.ok(!validLimit('first_byte_timeout','0.00001ns'));
});

test('inactive rules cannot be selected while a previously linked rule stays identifiable', () => {
  assert.deepEqual(selectRules([{ id: 2, is_active: 1 }, { id: 3, is_active: 0 }, { id: 4, is_active: false }], rule => String(rule.id)),
    [{ value: 2, label: '2', disabled: false }, { value: 3, label: '3', disabled: true }, { value: 4, label: '4', disabled: true }]);
});

test('typing or clearing one alias never resets siblings', () => {
  const base = { a: 'alias1', b: 'alias2' };
  assert.deepEqual(setAlias(base, 'a', ''), { b: 'alias2' });
  assert.deepEqual(setTargetAlias({ a: { 2: 'a' }, b: { 2: 'b' } }, 'a', '2', ' '), { b: { 2: 'b' } });
  assert.deepEqual(setTargetAlias({ a: { 2: 'a' } }, 'a', '3', 'new'), { a: { 2: 'a', 3: 'new' } });
  assert.equal(base.a, 'alias1');
});
