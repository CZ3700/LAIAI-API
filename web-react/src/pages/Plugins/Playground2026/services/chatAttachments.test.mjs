import { test } from 'node:test';
import assert from 'node:assert/strict';
import { prepareChat, parts } from './chatAttachments.ts';

const signal = new AbortController().signal;
const message = (images, content = 'describe') => ({ role: 'user', content, parts: JSON.stringify(images) });
const attachment = { id: 9, file_name: 'photo.png', file_url: 'https://example.test/signed?old' };
const saved = message([{ type: 'image', asset_id: 9, name: 'photo.png', url: attachment.file_url }]);
const legacy = message([{ type: 'image', url: 'https://example.test/other?old' }], '');

test('historical and new images are re-resolved once, ordered, and stored by id without signed links', async () => {
  let calls = 0;
  const result = await prepareChat([saved, legacy], 'next', [attachment], async (images, s) => {
    calls++;
    assert.equal(s, signal);
    assert.deepEqual(images, [{ asset_id: 9 }, { url: 'https://example.test/other?old' }]);
    return { data: ['https://example.test/photo?fresh', 'https://example.test/other?fresh'] };
  }, signal);
  assert.equal(calls, 1);
  assert.deepEqual(result.images, [{ type: 'image', asset_id: 9, name: 'photo.png' }]);
  assert.deepEqual(parts(message(result.images)), result.images);
  assert.equal(result.prompts[0].content[1].image_url.url, result.prompts[2].content[1].image_url.url);
  assert.equal(result.prompts[1].content[0].image_url.url, 'https://example.test/other?fresh');
  assert.doesNotMatch(JSON.stringify(result), /old/);
});

test('missing, expired or private references stop the submission without a stale URL fallback', async () => {
  for (const data of [[], [''], ['/v1/tasks/abc/artifacts/1/content'], ['http://example.test/file']]) {
    await assert.rejects(prepareChat([saved], 'next', [], async () => ({ data }), signal));
  }
  await assert.rejects(prepareChat([saved], 'next', [], async () => { throw new Error('unavailable'); }, signal));
});

test('plain text stays local and long histories refresh in bounded batches', async () => {
  const plain = await prepareChat([{ role: 'assistant', content: 'a' }], 'b', [], assert.fail, signal);
  assert.deepEqual(plain.prompts, [{ role: 'assistant', content: 'a' }, { role: 'user', content: 'b' }]);
  const history = Array.from({ length: 102 }, (_, i) => message([{ type: 'image', asset_id: i + 1 }]));
  const sizes = [];
  const resolved = await prepareChat(history, 'c', [], async images => {
    sizes.push(images.length);
    return { data: images.map(i => 'https://example.test/' + i.asset_id) };
  }, signal);
  assert.deepEqual(sizes, [100, 2]);
  assert.equal(resolved.prompts[101].content[1].image_url.url, 'https://example.test/102');
  await assert.rejects(prepareChat(history, '', [], assert.fail, AbortSignal.abort()), { name: 'AbortError' });
});
