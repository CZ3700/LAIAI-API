import assert from 'node:assert/strict';
import test from 'node:test';
import { variantsOf, overviewModels, searchModels, isChat, matchingIdentities, modelChoices } from './catalog.ts';

test('A switcher shows all distinct routes within the active group, including exact-case variants', () => {
  const entries = Array.from({length: 25}, (_, i) => ({model_id: 'alpha-' + i, groups: ['team']}));
  const guest = {model_id: 'alpha-guest', groups: ['guest']};
  const match = {model_id: 'Alpha-1', groups: ['team']};
  const family = {model_id: 'alpha', variants: [...entries, guest, match]};
  const list = modelChoices([family, match, {}], 'team');
  assert.equal(list.length, 26);
  assert.equal(matchingIdentities(list, 'alpha').length, 26);
  assert.equal(matchingIdentities(list, 'Alpha-1')[0], match);
  assert.equal(matchingIdentities(list, 'alpha-1')[0], entries[1]);
  assert.deepEqual(matchingIdentities(list, 'guest'), []);
  assert.deepEqual(modelChoices([family], 'guest'), [guest]);
  assert.equal(modelChoices([family], 'all').length, 27);
});
import { publicProvider, publicModel } from './providerBrand.ts';
import { quickstartRequest } from './requests.ts';
import { columns, rows, terrain, project, waypoint } from './atlas/projection.ts';
import { coast } from './atlas/coast.ts';

const one = { type_id: '1', provider_id: 7, model_id: 'alpha-mini' };
const two = { type_id: 2, provider_id: 7, model_id: 'alpha-image' };
const three = { type_id: 1, provider_id: 8, model_id: 'beta', provider_name: '示例厂商' };
const models = [one, two, three];

test('Text category searches find legacy chat models and preserve their exact route', () => {
  const text = { ...one, type_name: '对话', type_name_en: 'Chat' };
  const image = { ...two, type_name: '图片', name: '文本生图' };
  const embeddings = { ...three, type_name: '向量', model_id: 'text-embedding-3' };
  const list = [image, embeddings, text];
  for (const query of ['LLM', '文本', 'Chat', '聊天', 'Texto', 'テキスト', '텍스트', 'ข้อความ', 'Văn bản']) {
    assert.deepEqual(searchModels(list, query), [text]);
  }
  assert.deepEqual(searchModels(list, 'text'), [embeddings]);
  assert.deepEqual(searchModels(list, '文本生图'), [image]);
  assert.equal(searchModels([...list, { ...image, model_id: 'LLM' }], 'llm')[0].model_id, 'LLM');
  assert.ok(isChat({ ...text, type_name: '文本', type_name_en: 'LLM' }, []));
  assert.equal(isChat({ ...two, type_name: '文本向量' }, []), false);
});

test('Catalog exposes individual routable IDs, skips empty entries and diversifies providers', () => {
  assert.deepEqual(variantsOf([{ variants: [one,two] }, three, {}]), models);
  assert.deepEqual(overviewModels(models, null, 2), [one, three]);
  assert.deepEqual(overviewModels(models, 1), [one, three]);
  assert.deepEqual(overviewModels(models, 2), [two]);
  assert.deepEqual(overviewModels(models, 3), []);
});

test('An exact ID outranks partial hits and both brand names and model IDs can be searched', () => {
  const last = {model_id: 'alpha'};
  assert.equal(searchModels([...Array(7).fill(one), last], ' ALPHA ')[0], last);
  assert.deepEqual(searchModels(models, '厂商'), [three]);
  assert.deepEqual(searchModels(models, 'nothing'), []);
});

test('The chat classification needs matching type metadata', () => {
  const types = [{ id: 1, name: '聊天' }, { id: 2, name_en: 'Image' }];
  assert.ok(isChat(one, types));
  assert.equal(isChat(two, types), false);
  assert.equal(isChat({model_id: 'chat-image'}, []), false);
});

const base = 'https://gateway.example/v1';
const quickstart = overrides => quickstartRequest({
  baseUrl: base, models, types: [{id: 1, name: '聊天'}, {id: 2, name_en: 'Image'}],
  client: 'cURL', protocol: 'OpenAI', greeting: 'こんにちは！', scene: 'Clear skies',
  ...overrides,
});

test('Examples list permitted models first, then use exact IDs and localized prompts for the requested type', () => {
  for (const client of ['cURL', 'Python', 'JavaScript']) {
    const list = quickstart({ client, selected: '' });
    assert.equal(list.endpoint, base + '/models');
    assert.equal(list.keyHref, '/apikeys');
    assert.ok(list.code.includes(list.endpoint));
    const chat = quickstart({ client, selected: one.model_id });
    assert.equal(chat.endpoint, base + '/chat/completions');
    assert.ok(chat.code.includes(one.model_id));
    assert.ok(chat.code.includes('こんにちは！'));
    assert.ok(chat.code.includes('LAIAI_API_KEY'));
    const image = quickstart({ client, selected: two.model_id });
    assert.equal(image.endpoint, base + '/images/generations');
    assert.ok(image.code.includes('Clear skies'));
    assert.ok(!image.code.includes('/chat/completions'));
  }
});

test('Unknown, removed, unsupported and differently cased IDs never produce a generation request', () => {
  for (const [model, selected] of [
    [{ model_id: 'Custom' }, 'Custom'],
    [{ model_id: 'edit', type_name_en: 'Image', feature_keys: ['image-edit'] }, 'edit'],
    [one, two.model_id], [one, one.model_id.toUpperCase()],
  ]) {
    const request = quickstart({ models: [model], selected });
    assert.equal(request.method, 'GET');
    assert.equal(request.endpoint, base + '/models');
    assert.equal(request.example.payload, undefined);
    if (model.model_id !== selected) assert.equal(request.keyHref, '/apikeys');
  }
});

test('Homepage can use every explicit model capability, even when not attached to a type table', () => {
  const id = 'vendor/file A+&變體#2';
  for (const [type, path, feature] of [
    ['Embedding', '/embeddings'], ['Rerank', '/rerank'], ['Video', '/video/generations', 'text-to-video'],
    ['Audio', '/audio/speech', 'tts'],
  ]) {
    const request = quickstart({
      selected: id, models: [{ model_id: id, type_name_en: type, feature_keys: feature ? [feature] : [] }],
    });
    assert.equal(request.method, 'POST');
    assert.equal(request.endpoint, base + path);
    assert.equal(request.example.payload.model, id);
    assert.equal(new URL(request.keyHref, base).searchParams.get('model'), id);
    if (type === 'Video') assert.ok(request.example.poll);
    if (type === 'Audio') assert.ok(request.example.audio);
  }
});

test('Native protocols keep the correct origin and headers, unavailable choices fall back to the current model', () => {
  const gemini = { model_id: 'gemini-2.5-flash', type_name: '聊天' };
  const google = quickstart({ baseUrl: base + '/', models: [gemini], selected: gemini.model_id, protocol: 'Gemini' });
  assert.equal(google.endpoint, 'https://gateway.example/v1beta/models/gemini-2.5-flash:generateContent');
  assert.ok(google.code.includes('x-goog-api-key'));
  const claude = { model_id: 'claude-sonnet-4', type_name_en: 'Chat' };
  const anthropic = quickstart({ models: [claude], selected: claude.model_id, protocol: 'Anthropic' });
  assert.equal(anthropic.endpoint, base + '/messages');
  assert.ok(anthropic.code.includes('x-api-key'));
  assert.equal(quickstart({ selected: two.model_id, protocol: 'Anthropic' }).endpoint, base + '/images/generations');
});

test('Unlisting and adding models updates all relay destinations without placeholder entries', () => {
  assert.deepEqual(variantsOf([]), []);
  assert.deepEqual(variantsOf([one]), [one]);
  for (const count of [2, 3, 5, 21, 22, 40, 126, 513]) {
    const data = Array.from({ length: count }, (_,i) => ({model_id: 'm/' + i, provider_id: i % 9}));
    const previous = variantsOf(data);
    const next = variantsOf([...data.slice(1), two]);
    assert.equal(previous.length, count);
    assert.deepEqual(next, [...data.slice(1), two]);
    assert.equal(next.length, count);
    assert.equal(data[0].model_id, 'm/0');
    const coords = next.map((_, i) => waypoint(i,count));
    assert.equal(new Set(coords.map(p => JSON.stringify(p))).size, count);
    for (const p of coords) assert.ok(p.left > 0 && p.left < 100 && p.top > 0 && p.top < 100);
  }
});

test('Orbit keeps distinct case-sensitive IDs and follows the public catalog order', () => {
  const alt = {...one, model_id: 'ALPHA-MINI'};
  const routed = variantsOf([one, {variants: [two, alt]}, three]);
  assert.equal(searchModels([one,alt], 'ALPHA-MINI')[0], alt);
  assert.deepEqual(routed, [one, two, alt, three]);
});

test('Projected land and sea samples follow the orthographic grid', () => {
  const map = terrain(coast);
  assert.equal(map.length,rows*columns);
  assert.equal(coast.length,rows);
  for (const row of coast) {
    assert.equal(row.length%2,0);
    assert.ok(row.every((v,i) => v>=0 && v<=columns && (!i || v>=row[i-1])));
  }
  assert.equal(map[(90-48)*2*columns + 182*2],1);
  assert.equal(map[90*2*columns + 30*2],0);
  assert.equal(project(1,1),null);
  assert.deepEqual(project(0,0), {lon:180,lat:68,z:1});
  for (const x of [-1,0,1]) assert.ok(Number.isFinite(project(x,0).lon));
});

test('A public provider spans the Qwen, Wan and HappyWan families without changing their IDs or logos', () => {
  const provider = {id: 5, name: '通义千问', name_en: 'Qwen', logo: 'qwen'};
  assert.deepEqual(publicProvider(provider), {id: 5, name: '阿里巴巴', name_en: 'Alibaba', logo: 'alibabacloud'});
  assert.equal(publicProvider({id: 6, name: '阿里百炼', name_en: 'Qwen'}).name, '阿里巴巴');
  for (const name of ['阿里', '阿里巴巴', 'Alibaba', 'Alibaba Cloud']) {
    assert.equal(publicProvider({ name }).name, '阿里巴巴');
  }
  assert.equal(publicProvider({id: 5, name: 'DeepSeek'}).name, 'DeepSeek');
  assert.equal(publicProvider({name: '通義千問', logo: '/custom.svg'}).logo, '/custom.svg');
  const custom = {name: '自定义渠道', name_en: 'Qwen', logo: 'qwen'};
  assert.equal(publicProvider(custom), custom);

  const variants = ['qwen-plus', 'wan-3.0', 'happywan'].map(id => ({
    provider_id: provider.id, provider_name: provider.name, provider_name_en: provider.name_en,
    provider_logo: 'qwen', model_id: id, name: id.toUpperCase(), logo: id + '.svg',
  }));
  const original = { ...variants[0], variants };
  const rows = variantsOf([publicModel(original)]);
  assert.deepEqual(rows.map(m => [m.model_id, m.name, m.logo, m.provider_id]),
    variants.map(m => [m.model_id, m.name, m.logo, m.provider_id]));
  assert.equal(original.variants[0].provider_name, '通义千问');
  for (const keyword of ['阿里', '阿里巴巴', 'Alibaba', '阿里百炼']) assert.deepEqual(searchModels(rows, keyword), rows);
  for (const keyword of ['Qwen', '通义千问']) assert.deepEqual(searchModels(rows, keyword), [rows[0]]);
  assert.deepEqual(searchModels(rows, 'happywan'), [rows[2]]);
  assert.deepEqual(searchModels(rows.slice(0, 1), 'wan'), []);
});
