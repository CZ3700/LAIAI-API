import { test } from 'node:test';
import assert from 'node:assert/strict';
import { settleTask, recoverPending, persistOutput, temporaryWork, pendingDownloads } from './taskSettlement.ts';

test('a temporary image stays downloadable until it is visible, regardless of filters and replica lag', () => {
  const links = [{ url: 'inline' }, { id: 9, url: 'external' }, { id: 10, url: 'new' }];
  assert.equal(pendingDownloads(links, []), links);
  assert.equal(pendingDownloads(links, [{ id: 11, file_url: 'other', status: 'done' }]), links);
  assert.equal(pendingDownloads(links, [{ id: 9, file_url: '', status: 'pending' }]), links);
  const next = pendingDownloads(links, [{ id: 9, file_url: 'signed', status: 'done' }]);
  assert.deepEqual(next, [links[0], links[2]]);
  assert.equal(pendingDownloads(next, []), next);
});

test('temporary work is distinguishable from stored, pending and uploaded media', async () => {
  const work = { id: 3, media_type: 'image', source_type: 'work', status: 'done', file_url: 'https://example.test/img' };
  assert.ok(temporaryWork(work));
  for (const patch of [{ status: 'pending' }, { source_type: 'upload' }, { object_key: 'img' }, { file_url: '' }]) {
    assert.equal(temporaryWork({ ...work, ...patch }), false);
  }
  let requests = 0;
  const api = { persistAsset: async input => {
    requests++;
    assert.deepEqual(input, { asset_id: 3, media_type: 'image', source_url: work.file_url });
    return { persisted: true, file_url: 'https://example.test/saved', object_key: 'works/img', file_size: 65 };
  }};
  const { asset: saved } = await persistOutput(api, work, work.file_url);
  assert.equal(saved.object_key, 'works/img');
  assert.equal(temporaryWork(saved), false);
  assert.equal((await persistOutput(api, saved, saved.file_url)).asset, saved);
  assert.equal(requests, 1);
});

test('retrying a copy reports quota, disabled storage and unavailable sources without resubmitting', async () => {
  for (const reason of ['quota_exceeded', 'storage_not_configured']) {
    const api = { persistAsset: async () => ({ persisted: false, reason }) };
    assert.equal((await persistOutput(api, asset, task.result_url)).reason, reason);
  }
  const api = { persistAsset: async () => { throw new Error('upstream unavailable'); } };
  assert.equal((await persistOutput(api, asset, task.result_url)).reason, 'failed');
  await assert.rejects(persistOutput(api, asset, task.result_url, AbortSignal.abort()), { name: 'AbortError' });
});
const asset = { id: 1, media_type: 'video', status: 'pending', upstream_task_id: 't1' };
const task = { status: 'succeeded', result_url: 'https://example.test/v.mp4' };

test('a successful persist already updates the asset, never replace its object URL with a signed URL', async () => {
  const api = { persistAsset: async () => ({ persisted: true, file_url: 'https://signed.test/v.mp4' }) };
  await settleTask(api, asset, task, true, 'no video');
});

test('relative content with storage unavailable keeps the authorized proxy path', async () => {
  const writes = [];
  const api = { patchAssetRecord: async (_, patch) => writes.push(patch) };
  const url = '/v1/tasks/t1/artifacts/1/content';
  await settleTask(api, asset, { ...task, result_url: url }, false, 'no output');
  assert.deepEqual(writes, [{ status: 'done', file_url: url }]);
});

test('cancelled and empty results cannot complete, failed patches can be retried', async () => {
  const writes = [];
  const api = { patchAssetRecord: async (_, patch) => writes.push(patch) };
  assert.equal(await settleTask(api, asset, { status: 'running' }, true, 'failed'), false);
  await settleTask(api, asset, { status: 'cancelled', fail_reason: 'cancelled' }, true, 'failed');
  await settleTask(api, asset, { status: 'succeeded' }, true, 'missing');
  assert.deepEqual(writes, [{ status: 'error', error_message: 'cancelled' }, { status: 'error', error_message: 'missing' }]);
  await assert.rejects(settleTask({ patchAssetRecord: async () => { throw new Error('retry'); } }, asset, task, false, 'failed'));
});

test('pending task recovery paginates only pending works', async () => {
  const items = [];
  await recoverPending(async query => {
    assert.equal(query.status, 'pending');
    assert.equal(query.source, 'work');
    return { data: [{ ...asset, id: query.page, upstream_task_id: 'task' + query.page }], total: 2, per_page: 1 };
  }, a => items.push(a.id), new AbortController().signal);
  assert.deepEqual(items, [1, 2]);
});

test('relative content is sent to the authenticated persist handler when configured', async () => {
  const url = '/v1/video/generations/t1/content';
  const api = {
    persistAsset: async payload => {
      assert.equal(payload.source_url, url);
      assert.equal(payload.asset_id, 1);
      return { persisted: true };
    }
  };
  await settleTask(api, asset, { ...task, result_url: url }, true, 'missing');
});

test('video jobs reserve a pending record before one billable submission, then register the linked job', async () => {
  const { submitVideoTask } = await import('./taskSettlement.ts');
  const calls = [];
  const api = {
    createAssetRecord: async body => { calls.push(body.status); return asset; },
    patchAssetRecord: async (_, patch) => { calls.push(patch.upstream_task_id); return { ...asset, ...patch }; },
  };
  const result = await submitVideoTask(api, async () => { calls.push('request'); return { task_id: 'job_1', status: 'queued' }; },
    {}, new AbortController().signal, a => calls.push('register ' + a.upstream_task_id), 'failed');
  assert.equal(result.linked, true);
  assert.deepEqual(calls, ['pending', 'request', 'job_1', 'register job_1']);
});

test('an immediate video result retains a fallback asset and then persists via the verified task path', async () => {
  const { submitVideoTask } = await import('./taskSettlement.ts');
  const calls = [];
  const api = {
    createAssetRecord: async () => asset,
    patchAssetRecord: async (_, patch) => { calls.push(patch); return { ...asset, ...patch }; },
    persistAsset: async input => { calls.push(input); return { persisted: true, file_url: 'https://stored.test/a.mp4', file_size: 34 }; },
  };
  const result = await submitVideoTask(api, async () => ({ id: 'v1', status: 'success', url: 'http://mock.test/tmp.mp4' }),
    {}, new AbortController().signal, () => { }, 'failed', true);
  assert.deepEqual(calls, [
    { status: 'done', file_url: '/v1/videos/v1/content', upstream_task_id: 'v1' },
    { asset_id: asset.id, source_url: '/v1/videos/v1/content', media_type: 'video' },
  ]);
  assert.equal(result.asset.file_url, 'https://stored.test/a.mp4');
  assert.equal(result.asset.file_size, 34);
});

test('a failed association does not repeat a billable request or mark an existing task failed', async () => {
  const { submitVideoTask } = await import('./taskSettlement.ts');
  let requests = 0;
  const ids = [];
  const api = { createAssetRecord: async () => asset, patchAssetRecord: async () => { throw new Error('offline'); } };
  const result = await submitVideoTask(api, async () => { requests++; return { id: 'running-job' }; }, {},
    new AbortController().signal, task => ids.push(task.upstream_task_id), 'failed');
  assert.equal(result.linked, false);
  assert.deepEqual(ids, ['running-job']);
  assert.equal(requests, 1);
});

test('session loss during reservation prevents the billable request', async () => {
  const { submitVideoTask } = await import('./taskSettlement.ts');
  const controller = new AbortController();
  const api = { createAssetRecord: async () => { controller.abort(); return asset; } };
  let requested = false;
  await assert.rejects(submitVideoTask(api, async () => { requested = true; }, {}, controller.signal, () => { }, 'failed'), { name: 'AbortError' });
  assert.equal(requested, false);
});

test('after a lost acknowledgement only the receipt is retried, so pending work survives a reload', async () => {
  const { submitVideoTask, saveVideoReceipt } = await import('./taskSettlement.ts');
  const record = { ...asset, upstream_task_id: '' };
  const patches = [];
  let queued;
  let submissions = 0;
  const api = {
    createAssetRecord: async () => record,
    patchAssetRecord: async (id, patch) => {
      assert.equal(id, record.id);
      patches.push(patch);
      if (patches.length === 1) throw new Error('offline');
      return Object.assign(record, patch);
    },
  };
  const { signal } = new AbortController();
  await submitVideoTask(api, async () => { submissions++; return { task_id: 'receipt' }; },
    {}, signal, row => { queued = row; }, 'failed');
  const linked = await saveVideoReceipt(api, queued, true, signal);
  const restored = [];
  await recoverPending(async () => ({ data: [record], total: 1 }), row => restored.push(row.upstream_task_id), signal);
  assert.deepEqual(restored, ['receipt']);
  assert.equal(await saveVideoReceipt(api, linked, true, signal), linked);
  assert.deepEqual(patches, [{ upstream_task_id: 'receipt' }, { upstream_task_id: 'receipt' }]);
  assert.equal(submissions, 1);
});

test('a synchronous URL-only result can be linked and stored without polling a missing task', async () => {
  const { submitVideoTask, saveVideoReceipt } = await import('./taskSettlement.ts');
  const url = 'https://example.test/v.mp4';
  const record = { ...asset, upstream_task_id: '' };
  let queued;
  let attempts = 0;
  const api = {
    createAssetRecord: async () => record,
    patchAssetRecord: async (_, patch) => {
      if (!attempts++) throw new Error('offline');
      assert.deepEqual(patch, { status: 'done', file_url: url });
      return { ...record, ...patch };
    },
    persistAsset: async input => {
      assert.equal(input.source_url, url);
      return { persisted: true, file_url: 'https://stored.test/clip.mp4' };
    },
  };
  const { signal } = new AbortController();
  await submitVideoTask(api, async () => ({ url }), {}, signal, row => { queued = row; }, 'failed', true);
  const controller = new AbortController();
  controller.abort();
  await assert.rejects(saveVideoReceipt(api, queued, true, controller.signal), { name: 'AbortError' });
  const linked = await saveVideoReceipt(api, queued, true, signal);
  assert.equal(linked.status, 'done');
  assert.equal(linked.file_url, 'https://stored.test/clip.mp4');
  assert.equal(attempts, 2);
});

function receiptTab(t, blocked = false) {
  const saved = new Map();
  const original = Object.getOwnPropertyDescriptor(globalThis, 'sessionStorage');
  const tab = {
    setItem: (key, value) => saved.set(key, value),
    getItem: key => saved.get(key) ?? null,
    removeItem: key => saved.delete(key),
  };
  Object.defineProperty(globalThis, 'sessionStorage', {
    configurable: true,
    get() {
      if (blocked) throw new Error('disabled');
      return tab;
    },
  });
  t.after(() => {
    if (original) Object.defineProperty(globalThis, 'sessionStorage', original);
    else delete globalThis.sessionStorage;
  });
  return saved;
}

const unlinked = {
  ...asset, source_type: 'work', org_id: 11, user_id: 17, upstream_task_id: '',
  prompt: 'private prompt', file_url: 'https://example.test/private',
};

async function reloadPending(rows) {
  const pending = [];
  await recoverPending(async () => ({ data: rows, total: rows.length }),
    row => pending.push(row), new AbortController().signal);
  return pending;
}

test('refresh during a failed write restores only this account’s matching pending work', async t => {
  const { submitVideoTask, saveVideoReceipt } = await import('./taskSettlement.ts');
  const tab = receiptTab(t);
  let submissions = 0;
  const api = {
    createAssetRecord: async () => unlinked,
    patchAssetRecord: async () => { throw new Error('disconnected'); },
  };
  const { signal } = new AbortController();
  await submitVideoTask(api, async () => { submissions++; return { task_id: 'job-315' }; },
    {}, signal, () => {}, 'failed');
  assert.deepEqual([...tab.values()], ['job-315']);
  assert.doesNotMatch([...tab.keys()].join(' '), /private/);
  assert.deepEqual(await reloadPending([
    { ...unlinked, org_id: 2 }, { ...unlinked, user_id: 2 }, { ...unlinked, id: 2 },
    { ...unlinked, status: 'done' }, { ...unlinked, media_type: 'image' }, { ...unlinked, source_type: 'upload' },
  ]), []);
  const [pending] = await reloadPending([unlinked]);
  assert.deepEqual(pending.pendingLink, { upstream_task_id: 'job-315' });
  const linked = await saveVideoReceipt({
    patchAssetRecord: async (id, patch) => {
      assert.equal(id, unlinked.id);
      return { ...unlinked, ...patch };
    },
  }, pending, false, signal);
  assert.equal(linked.upstream_task_id, 'job-315');
  assert.equal(tab.size, 0);
  assert.equal(submissions, 1);
});

test('an acknowledged server task supersedes a stale receipt and URLs never enter tab storage', async t => {
  const { saveVideoReceipt, videoReceipt } = await import('./taskSettlement.ts');
  const tab = receiptTab(t);
  const offline = { patchAssetRecord: async () => { throw new Error('offline'); } };
  const remember = task => saveVideoReceipt(offline, videoReceipt(unlinked, task), false);
  await assert.rejects(remember({ status: 'done', url: unlinked.file_url }), /offline/);
  await assert.rejects(remember({ status: 'pending', id: unlinked.file_url }), /offline/);
  assert.equal(tab.size, 0);
  await assert.rejects(remember({ status: 'pending', id: 'job-old' }), /offline/);
  assert.equal(tab.size, 1);
  const authoritative = { ...unlinked, upstream_task_id: 'job-new' };
  assert.deepEqual(await reloadPending([authoritative]), [authoritative]);
  assert.equal(tab.size, 0);
});

test('disabled tab storage leaves the normal receipt write and poller usable', async t => {
  const { saveVideoReceipt, videoReceipt } = await import('./taskSettlement.ts');
  receiptTab(t, true);
  const task = videoReceipt(unlinked, { status: 'pending', id: 'job' });
  const api = { patchAssetRecord: async (_, patch) => ({ ...unlinked, ...patch }) };
  const linked = await saveVideoReceipt(api, task, false);
  assert.deepEqual(await reloadPending([unlinked, linked]), [linked]);
});
