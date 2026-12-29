import assert from 'node:assert/strict';
import test from 'node:test';
import { searchDocs } from './docSearch.ts';

const tree = [{ id: 1, title: 'API', slug: 'images', is_dir: true, children: [
  { id: 31, title: '生成图像', slug: 'images', is_dir: false },
  { id: 82, title: '视频', slug: 'video', is_dir: false },
  { id: 43, title: '写真', slug: 'retouch', is_dir: false },
  { id: 13, title: 'Texto', slug: 'chat-completions', is_dir: false },
] }];

test('searches the published tree by localized title, slug or path without inventing documents', () => {
  assert.deepEqual(searchDocs(tree, '生成图像').map(n => n.id), [31]);
  assert.deepEqual(searchDocs(tree, '  Chat   completions ').map(n => n.id), [13]);
  assert.equal(searchDocs(tree, 'POST https://example.org/v1/images/edits?q=1')[0].route, 'POST /v1/images/edits');
  assert.deepEqual(searchDocs(tree, '/v1/images/generations').map(n => n.id), [31]);
  assert.equal(searchDocs(tree, 'retouch')[0].title, '写真');
  assert.equal(searchDocs(tree, '#').length, 0);
  assert.equal(searchDocs([{ title: 'C# examples', is_dir: false, id: 91 }], 'C#')[0].id, 91);
  assert.equal(searchDocs(tree, '/v1/embeddings').length, 0);
  assert.equal(searchDocs([], 'image').length, 0);
});

test('shows canonical routes for task lookups, keeps all published matches', () => {
  const [result] = searchDocs(tree, 'GET /v1/video/generations/task-1/content');
  assert.equal(result.route, 'GET /v1/video/generations/{id}/content');
  assert.equal(searchDocs(tree, 'GET /v1/images/generations').length, 0);
  const pages = Array.from({length: 27}, (_, id) => ({ title: 'OpenAI ' + id, id, is_dir: false }));
  assert.deepEqual(searchDocs(pages, 'openai').map(n => n.id), pages.map(n => n.id));
});

test('prefers the published model discovery guide over the endpoint directory', () => {
  const pages = [
    { id: 1, title: '接口端点', slug: 'endpoints', is_dir: false },
    { id: 2, title: '模型列表查询', slug: 'site-api-models', is_dir: false },
  ];
  for (const route of ['GET /v1/models', 'GET /v1beta/models']) {
    assert.deepEqual(searchDocs(pages, route).map(({ id }) => id), [2, 1]);
  }
  assert.equal(searchDocs(pages, 'GET /api/v3/models')[0]?.id, 2);
});

test('matches media guides and puts the endpoint directory after specific articles', () => {
  const overview = { id: 10, title: '全部端点', slug: 'endpoints', is_dir: false };
  const pages = [overview, ...tree,
    { id: 72, title: 'GPT 图像生成', slug: 'gpt-image', is_dir: false },
    { id: 73, title: '生成视频', slug: 'volc-video', is_dir: false },
  ];
  const ids = query => searchDocs(pages, query).map(item => item.id);
  assert.deepEqual(ids('POST /v1/images/generations'), [31, 72, 10]);
  assert.deepEqual(ids('/v1/video/generations'), [82, 73, 10]);
  assert.deepEqual(ids('DELETE https://example.org/v1/video/generations/abc?x=1'), [82, 10]);
  assert.deepEqual(ids('GET /v1/models'), [10]);
  assert.deepEqual(ids('GET /v1/user/balance'), [10]);
  assert.deepEqual(ids('POST /v1/embeddings'), [10]);
  assert.deepEqual(ids('POST /v1beta/models/gemini-3:streamGenerateContent'), [10]);
  assert.equal(searchDocs(pages, '全部端点')[0].route, undefined);
  assert.equal(searchDocs(pages, '')[0].route, undefined);
});
