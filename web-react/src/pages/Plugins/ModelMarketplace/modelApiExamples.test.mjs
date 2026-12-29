import test from 'node:test';
import assert from 'node:assert/strict';
import { apiExamples, formatApiCode } from './modelApiExamples.ts';

const sample = { greeting: '你好！', scene: 'Thin morning mist.' };
const origin = 'https://gateway.example';
const clients = ['cURL', 'Python', 'JavaScript'];
const model = { model_id: 'vendor/model-X' };
const first = (type_name, feature_keys) => apiExamples({ ...model, type_name, feature_keys }, sample)[0];

test('Catalog aliases use the same gateway method as their main category', () => {
  for (const name of ['图像生成', '图片生成', 'img', 'picture', 'Image Generation']) {
    assert.equal(first(name).path, '/v1/images/generations');
    assert.equal(first(name, ['edit-image']).path, '/v1/models');
  }
  for (const name of ['视频生成', 'video_generation']) {
    assert.equal(first(name).path, '/v1/video/generations');
    assert.equal(first(name, ['image-to-video']).path, '/v1/models');
  }
  assert.equal(first('Embed').path, '/v1/embeddings');
  assert.equal(first('Reasoning').path, '/v1/chat/completions');
});

test('Text and LLM display labels keep the Chat Completions request format', () => {
  for (const name of ['文本', 'LLM', '对话', '聊天', 'Chat']) {
    assert.deepEqual(first(name), first('chat'));
    assert.equal(first(name).path, '/v1/chat/completions');
  }
  assert.equal(first('文本向量').path, '/v1/embeddings');
});

test('published guide candidates follow modality and model family, without inferring a request from the ID', () => {
  const guide = (model_id, type_name, feature_keys) => apiExamples({ model_id, type_name, feature_keys }, sample)[0];
  assert.deepEqual(guide('seedance-1-5-pro', '视频').articles, ['volc-video', 'video', 'endpoints']);
  assert.equal(guide('doubao-seedream-5-0', 'Image').articles[0], 'volc-image');
  assert.equal(guide('openai/gpt-image-1', 'Images').articles[0], 'gpt-image');
  assert.equal(guide('wan3.0-video', 'Video').articles[0], 'wan-video');
  assert.equal(guide('qwen-image-3.0', '图片').articles[0], 'wan-image');
  assert.equal(guide('kling-v3-omni', '图片').articles[0], 'kling-image');
  assert.equal(guide('kling-v3-omni', 'Video').articles[0], 'kling-video');
  assert.deepEqual(guide('unknown', 'Video').articles, ['video', 'endpoints']);
  assert.equal(guide('seedance-1-5-pro', undefined).articles[0], 'models');
  const discovery = guide('unknown', undefined).articles;
  assert.ok(discovery.includes('site-api-models') && discovery.indexOf('site-api-models') < discovery.indexOf('endpoints'));
  const ref = guide('happywan-3', 'Video', ['image-to-video']);
  assert.equal(ref.articles[0], 'wan-video');
  assert.equal(ref.path, '/v1/models');
  assert.equal(ref.payload, undefined);
});

test('preview text changes only the intended field in every supported protocol', () => {
  const input = "海面\nL'été \"bleu\"";
  const options = (type_name, id = model.model_id) => apiExamples({ model_id: id, type_name }, {
    ...sample, input, voice: 'warm-soprano',
  });
  assert.equal(options('Image')[0].payload.prompt, input);
  assert.equal(options('Video')[0].payload.prompt, input);
  assert.equal(options('Embedding')[0].payload.input, input);
  assert.equal(options('tts')[0].payload.voice, 'warm-soprano');
  assert.equal(options('rerank')[0].payload.query, input);
  assert.deepEqual(options('rerank')[0].payload.documents, [sample.greeting, sample.scene]);
  assert.equal(options('chat', 'gemini-2.5-pro')[1].payload.contents[0].parts[0].text, input);
  assert.equal(options('unknown')[0].payload, undefined);
  for (const example of options('chat', 'claude-sonnet-4')) {
    assert.equal(example.payload.messages[0].content, input);
    const curl = formatApiCode('cURL', origin, example);
    const raw = curl.slice(curl.indexOf("-d '") + 4, -1).replaceAll("'\"'\"'", "'");
    assert.deepEqual(JSON.parse(raw), example.payload);
    for (const client of ['Python', 'JavaScript']) {
      assert.ok(formatApiCode(client, origin, example).includes(JSON.stringify(input)));
    }
  }
});

test('Examples use the selected route ID and the request shape of each gateway endpoint', () => {
  for (const [type, path, body] of [
    ['对话', 'chat/completions', { messages: [{ role: 'user', content: sample.greeting }] }],
    ['Image', 'images/generations', { prompt: sample.scene }],
    ['視頻', 'video/generations', { prompt: sample.scene }],
    ['Embedding', 'embeddings', { input: sample.scene }],
    ['排序', 'rerank', { query: sample.scene, documents: [sample.greeting, sample.scene] }],
  ]) {
    const example = first(type);
    assert.equal(example.path, '/v1/' + path);
    assert.deepEqual(example.payload, { model: model.model_id, ...body });
    for (const client of clients) {
      const code = formatApiCode(client, origin, example);
      assert.ok(code.includes(origin + example.path));
      assert.ok(code.includes(model.model_id));
      assert.ok(code.includes('LAIAI_API_KEY'));
      assert.ok(code.includes('Bearer '));
    }
  }
  assert.equal(first('视频', ['文生视频']).poll, '/v1/video/generations/{id}');
  assert.equal(first('图片', ['create-image']).path, '/v1/images/generations');
});

test('Unknown, ambiguous, and reference-only models get a read-only key visibility example', () => {
  for (const example of [
    first('Audio'), first('音频', ['audio-gen']), first('图片', ['编辑图片']), first('Video', ['image-to-video']),
    first('封装'), first(undefined), apiExamples({ model_id: 'chat-image' }, sample)[0],
  ]) {
    assert.equal(example.path, '/v1/models');
    assert.equal(example.payload, undefined);
    for (const client of clients) {
      const code = formatApiCode(client, origin, example);
      assert.ok(code.includes(origin + '/v1/models'));
      assert.doesNotMatch(code, /post|chat\/completions|application\/json/i);
    }
  }
});

test('Speech needs an explicit capability and writes a binary file', () => {
  const speech = first('Audio', ['speech']);
  assert.equal(speech.payload.voice, '<VOICE_ID>');
  assert.deepEqual(first('音频', ['语音合成']), speech);
  for (const client of clients) {
    const code = formatApiCode(client, origin, speech);
    assert.match(code, /speech\.mp3/);
    assert.doesNotMatch(code, /response\.json/);
  }
});

test('Speech recognition uploads the selected model and a local audio file as multipart', () => {
  const stt = first('音频', ['语音识别']);
  assert.equal(stt.path, '/v1/audio/transcriptions');
  assert.deepEqual(stt.payload, { model: model.model_id });
  assert.deepEqual(first('STT'), stt);
  assert.deepEqual(first('Audio', ['speech-to-text']), stt);
  for (const client of clients) {
    const code = formatApiCode(client, origin, stt);
    assert.ok(code.includes(origin + stt.path));
    assert.ok(code.includes(model.model_id));
    assert.ok(code.includes('LAIAI_API_KEY'));
    assert.match(code, /audio\.mp3/);
    assert.doesNotMatch(code, /application\/json|Content-Type/i);
  }
  assert.match(formatApiCode('cURL', origin, stt), /file=@audio\.mp3/);
  assert.match(formatApiCode('Python', origin, stt), /files=\{"file":/);
  assert.match(formatApiCode('JavaScript', origin, stt), /form\.append\("file",/);
  assert.deepEqual(apiExamples({ ...model, type_name: 'Audio', feature_keys: ['tts', 'stt'] }, sample)
    .map(item => item.path), ['/v1/audio/speech', '/v1/audio/transcriptions']);
});

test('Claude and Gemini native calls have separate payloads and authentication', () => {
  const [standard, claude] = apiExamples({ model_id: 'claude-sonnet-4', type_name_en: 'Chat' }, sample);
  assert.equal(standard.path, '/v1/chat/completions');
  assert.equal(claude.path, '/v1/messages');
  assert.equal(claude.payload.max_tokens, 1024);
  const [, gemini] = apiExamples({ model_id: 'gemini-2.5-flash', type_name: '聊天' }, sample);
  assert.equal(gemini.path, '/v1beta/models/gemini-2.5-flash:generateContent');
  assert.equal(gemini.payload.contents[0].parts[0].text, sample.greeting);
  for (const client of clients) {
    const messages = formatApiCode(client, origin, claude);
    assert.match(messages, /x-api-key/);
    assert.match(messages, /anthropic-version/);
    assert.match(formatApiCode(client, origin, gemini), /x-goog-api-key/);
  }
  const alias = apiExamples({ model_id: 'gemini-v1/alias', type_name: '聊天' }, sample);
  assert.equal(alias.length, 1);
});

test('Treat punctuation and non-ASCII model IDs as data in all three snippets', () => {
  const id = "细节/quote's \"model\"\n例";
  const example = apiExamples({ model_id: id, type_name: 'Chat' }, sample)[0];
  const curl = formatApiCode('cURL', origin, example);
  const raw = curl.slice(curl.indexOf("-d '") + 4, -1).replaceAll("'\"'\"'", "'");
  assert.deepEqual(JSON.parse(raw), example.payload);
  for (const client of ['Python', 'JavaScript']) {
    assert.ok(formatApiCode(client, origin, example).includes(JSON.stringify(id)));
  }
});

test('Legacy capability labels cannot turn a reference-only route into a text prompt', () => {
  const route = (type_name, feature_attributes) => apiExamples({ ...model, type_name, feature_attributes }, sample)[0];
  assert.equal(route('视频', '["图生视频"]').path, '/v1/models');
  assert.equal(route('图像', '编辑图片').path, '/v1/models');
  assert.equal(route('图片', '创建图片,编辑图片').path, '/v1/images/generations');
  assert.equal(route('音频', ['语音合成']).path, '/v1/audio/speech');
});
