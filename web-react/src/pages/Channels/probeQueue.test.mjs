import assert from 'node:assert/strict';
import { setImmediate as yieldTick } from 'node:timers/promises';
import test from 'node:test';
import { probeJobs, runProbeQueue, parseProbeBody } from './probeQueue.ts';

test('probes skip disabled members and never fall back to a direct request for an empty HA group', () => {
  assert.deepEqual(probeJobs(['m1'], []), []);
  assert.deepEqual(probeJobs(['m1'], [{ id: 3, status: 0 }]), []);
  assert.deepEqual(probeJobs(['m1', 'm1', 'm2'], [{ id: 3, status: 0 }, { id: 7, status: 1 }]),
    [{ model: 'm1', subId: 7, key: 'm1_7' }, { model: 'm2', subId: 7, key: 'm2_7' }]);
  assert.deepEqual(probeJobs(['m1']), [{ model: 'm1', key: 'm1' }]);
});

test('queue counts failures, limits parallelism, and drops unsent requests on navigation', async () => {
  const session = new AbortController();
  const jobs = probeJobs(Array.from({ length: 13 }, (_, i) => String(i)));
  let pending = 0, max = 0, sent = 0;
  const failed = await runProbeQueue(jobs, session.signal, async job => {
    pending++;
    max = Math.max(pending, max);
    await yieldTick();
    pending--;
    return job.model !== '5';
  });
  assert.equal(max, 3);
  assert.equal(failed, 1);
  await runProbeQueue(jobs, session.signal, async () => {
    sent++;
    await yieldTick();
    session.abort();
    return true;
  });
  assert.equal(sent, 3);
});

test('only JSON objects can override the default request body', () => {
  for (const raw of ['{}x', 'null', '[]', '25', '"oops"']) assert.throws(() => parseProbeBody(raw));
  assert.deepEqual(parseProbeBody('{"prompt":"test"}'), { prompt: 'test' });
});
