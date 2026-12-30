import { test } from 'node:test';
import assert from 'node:assert/strict';
import { loadTaskOutputs, inlineImageBlob, taskArtifacts, isRelayContentUrl, readImageResults, readMediaTask, streamCompletion } from './mediaResults.ts';

test('relay content uses only supported relative paths', () => {
  for (const path of ['/v1/tasks/a_b-9/artifacts/1/content', '/v1/videos/ab/content', '/v1/video/generations/v-1/content']) {
    assert.equal(isRelayContentUrl(path), true);
  }
  for (const path of ['https://example.test/v1/videos/id/content', '/v1/videos/id/content?key=x', 'blob:test', '/v1/videos/../content']) {
    assert.equal(isRelayContentUrl(path), false);
  }
});

test('both async task formats and terminal failure are recognized', () => {
  assert.deepEqual(readMediaTask({ task_id: 'abc', status: 'queued' }), { id: 'abc', status: 'pending', url: '', error: '' });
  assert.equal(readMediaTask({ id: 'abc', status: 'succeeded', data: [{ url: '/v1/tasks/abc/artifacts/1/content' }] }).url, '/v1/tasks/abc/artifacts/1/content');
  assert.equal(readMediaTask({ status: 'success', result: { video_url: 'https://example.test/v.mp4' } }).url, 'https://example.test/v.mp4');
  assert.equal(readMediaTask({ video_url: 'https://example.test/a.mp4' }).status, 'done');
  assert.equal(readMediaTask({ output: { url: 'https://example.test/a.mp4' } }).url, 'https://example.test/a.mp4');
  assert.equal(readMediaTask({ data: { url: 'https://example.test/a.mp4' } }).url, 'https://example.test/a.mp4');
  assert.equal(readMediaTask({ status: 'cancelled', fail_reason: 'cancelled' }).status, 'error');
  assert.equal(readMediaTask({ status: 'succeeded' }).status, 'error');
  assert.equal(readMediaTask({ status: 'failed', error: { message: 'upstream failed' } }).error, 'upstream failed');
});

test('empty results do not count as generated images', () => {
  assert.deepEqual(readImageResults({ data: [{ url: '' }, {}, { url: 'https://example.test/x' }, { b64_json: 'YWJj' }] }, 'jpeg'),
    ['https://example.test/x', 'data:image/jpeg;base64,YWJj']);
  assert.deepEqual(readImageResults({ data: [], error: 'no output' }), []);
  assert.deepEqual(readImageResults({ result: { image_url: 'https://example.test/y' } }), ['https://example.test/y']);
});

function stream(text) {
  const data = new TextEncoder().encode(text);
  return new ReadableStream({
    start(controller) {
      for (let pos = 0; pos < data.length; pos += 3) controller.enqueue(data.subarray(pos, pos + 3));
      controller.close();
    }
  });
}

test('split UTF-8 and terminal SSE without newline are decoded', async () => {
  const deltas = [];
  await streamCompletion(stream(': ping\r\ndata: {"choices":[{"delta":{"reasoning_content":"想"}}]}\r\n\r\ndata: {"choices":[{"delta":{"content":"好"}}]}\n\ndata: {"usage":{"total_tokens":2}}\n\ndata: [DONE]'), d => deltas.push(d));
  assert.equal(deltas[0].reasoning, '想');
  assert.equal(deltas[1].content, '好');
  assert.equal(deltas.at(-1).usage.total_tokens, 2);
});

test('streaming errors, truncated responses and empty completions cannot become saved replies', async () => {
  for (const text of ['data: {"error":{"message":"busy"}}\n\n', 'data: {"choices":[{"delta":{"content":"partial"}}]}\n', 'data: [DONE]', 'data: {invalid}\n\ndata: [DONE]']) {
    await assert.rejects(streamCompletion(stream(text), () => { }));
  }
});

test('a relay returning plain completion JSON is not silently discarded', async () => {
  let content = '';
  await streamCompletion(stream('{"choices":[{"message":{"content":"ok"}}],"usage":{"total_tokens":1}}'), d => content += d.content || '');
  assert.equal(content, 'ok');
});


test('http task results use same-origin authorized media, preserving signed https and verified relative paths', () => {
  const http = 'http://127.0.0.1:1234/clip.mp4';
  const https = 'https://example.test/clip.mp4?expires=5';
  assert.equal(readMediaTask({ task_id: 'task_1', status: 'success', video_url: http }).url, '/v1/videos/task_1/content');
  assert.equal(readMediaTask({ id: 'task-2', url: https }).url, https);
  assert.equal(readMediaTask({ url: http }, 'known-id').url, '/v1/videos/known-id/content');
  assert.equal(readMediaTask({ id: '../bad', url: http }).url, http);
  assert.equal(readMediaTask({ id: 'task', url: '/v1/tasks/task/artifacts/1/content' }).url, '/v1/tasks/task/artifacts/1/content');
});

test('media links exclude executable protocols and unverified relative paths', async () => {
  const { safeMediaUrl } = await import('./mediaResults.ts');
  for (const link of ['https://example.test/a', 'http://127.0.0.1/video.webm', '/v1/videos/a-b/content', 'data:audio/mpeg;base64,QW==', 'data:video/mp4;base64,QW==', 'blob:https://example.test/b']) {
    assert.equal(safeMediaUrl(link), link);
  }
  for (const link of ['javascript:alert(1)', '/unmanaged-path', '//untrusted.test/path', 'data:text/html;base64,QW==', 'data:image/svg+xml;base64,QW==', 'http:///', 'https://user:pass@example.test/path']) {
    assert.equal(safeMediaUrl(link), '');
  }
});

test('relay errors expose localized categories without overriding configured error mappings', async () => {
  const { mediaErrorKey, mediaError } = await import('./mediaResults.ts');
  assert.equal(mediaErrorKey('billing error'), 'billingError');
  assert.equal(mediaErrorKey('insufficient quota'), 'insufficientQuota');
  assert.equal(mediaErrorKey('rate limit exceeded'), 'rateLimit');
  assert.equal(mediaError({ error: { message: 'billing error' } }, 'try again', [{ pattern: 'billing', message: 'Custom' }]), 'Custom');
});

test('older temporary video records are playable without rewriting user uploads or stored URLs', async () => {
  const { playableAsset } = await import('./mediaResults.ts');
  const source = { file_url: 'http://mock.test/clip.mp4', media_type: 'video', source_type: 'work', upstream_task_id: 'task-4' };
  assert.equal(playableAsset(source).file_url, '/v1/videos/task-4/content');
  assert.equal(playableAsset({ ...source, source_type: 'upload' }).file_url, source.file_url);
  assert.equal(playableAsset({ ...source, object_key: 'output/clip.mp4' }).file_url, source.file_url);
  assert.equal(playableAsset({ ...source, media_type: 'image' }).file_url, source.file_url);
});

test('task output list is scoped to this task and recognizes additional videos, covers and frames', () => {
  const item = (kind, ordinal, id = 'abc') => ({
    kind, ordinal, url: '/v1/tasks/' + id + '/artifacts/' + ordinal + '/content',
  });
  const artifacts = [
    item('video', 1), item('cover', 2), item('last_frame', 3), item('video', 4),
    item('image', 5, 'another'), item('video', 1), item('other', 6), item('image', 0),
    { ...item('video', 7), url: 'https://example.test/file' }, null,
  ];
  const response = { id: 'abc', status: 'success', artifacts };
  assert.deepEqual(taskArtifacts(response, 'abc').map(a => a.kind), ['video', 'cover', 'last_frame', 'video']);
  assert.equal(readMediaTask(response).url, item('video', 1).url);
  assert.equal(readMediaTask({ ...response, artifacts: [item('cover', 2)] }).status, 'error');
  assert.deepEqual(taskArtifacts(response, 'other'), []);
  assert.deepEqual(taskArtifacts({ id: 'abc', artifacts: null }, 'abc'), []);
});

test('inline image results are decoded without a connect-src data request', async () => {
  const source = Buffer.alloc(123456, 222);
  const blob = inlineImageBlob('data:image/png;base64,' + source.toString('base64'));
  assert.equal(blob.type, 'image/png');
  assert.equal(blob.size, source.length);
  assert.deepEqual(Buffer.from(await blob.arrayBuffer()), source);
  assert.throws(() => inlineImageBlob('data:image/svg+xml;base64,WA=='));
  assert.throws(() => inlineImageBlob('data:image/png;base64,'));
  assert.throws(() => inlineImageBlob('data:image/png;base64,***'));
});

test('preview reads ordinary jobs without asking legacy providers for an artifact collection', async () => {
  const item = { ordinal: 1, kind: 'video', url: '/v1/tasks/v2/artifacts/1/content' };
  const calls = [];
  const api = {
    getTaskStatus: async id => { calls.push('get:' + id); return { id, artifacts: id === 'v2' ? [item] : undefined }; },
    listTaskArtifacts: async id => { calls.push('artifacts:' + id); return [item]; },
  };
  assert.deepEqual(await loadTaskOutputs(api, 'v1', '/v1/videos/v1/content'), []);
  assert.deepEqual(await loadTaskOutputs(api, 'v2', 'https://storage.example.test/movie'), [item]);
  assert.deepEqual(await loadTaskOutputs(api, 'v2', item.url), [item]);
  assert.deepEqual(calls, ['get:v1', 'get:v2', 'artifacts:v2']);
});
