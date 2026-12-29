import assert from 'node:assert/strict';
import test from 'node:test';
import { exportQuery, getAsyncFinalStatus, LOG_EXPORT_FIELDS, LOG_EXPORT_LIMIT } from './logRuntime.ts';

test('usage CSV offers only the eight columns returned by the server and identifies its units', () => {
  assert.equal(LOG_EXPORT_LIMIT, 5000);
  assert.deepEqual(LOG_EXPORT_FIELDS.map(field => field.key), [
    'time', 'log_id', 'model', 'status_code', 'latency_ms', 'prompt_tokens', 'completion_tokens', 'cost_usd',
  ]);
  assert.equal(LOG_EXPORT_FIELDS[0].unit, 'UTC');
  assert.equal(LOG_EXPORT_FIELDS.at(-1).unit, 'USD');
});

test('export preserves the applied dates, scope, zero status and filters without pagination', () => {
  for (const scope of ['archive', 'hot', 'self']) {
    const filters = {
      scope, start_date: '2030-04-01 00:00:00', end_date: '2030-04-02 00:00:00',
      action_type: '视觉', model: 'sample', status_code: 0, user_group: '自定义',
    };
    const applied = { ...filters, page: 4, per_page: 50, known_total: 180 };
    const snapshot = exportQuery(applied);
    assert.deepEqual(snapshot, filters);
    assert.equal(applied.page, 4);
    applied.model = 'unsubmitted change';
    assert.equal(snapshot.model, 'sample');
  }
});

test('only explicit cancellation is labelled as cancelled, with pending and failure preserved', () => {
  const task = { task_id: 'sample-task', status_code: 499 };
  assert.equal(getAsyncFinalStatus({ ...task, status: 'cancelled' }), 'cancelled');
  assert.equal(getAsyncFinalStatus({ ...task, response_content: '{"data":{"status":"canceled"}}' }), 'cancelled');
  assert.equal(getAsyncFinalStatus({ ...task, status: 'failed' }), 'failed');
  assert.equal(getAsyncFinalStatus({ ...task, status_code: 0, billing_frozen: true }), 'pending');
  assert.equal(getAsyncFinalStatus({ ...task, status_code: 200, response_content: '{"status":"succeeded"}' }), 'succeeded');
});
