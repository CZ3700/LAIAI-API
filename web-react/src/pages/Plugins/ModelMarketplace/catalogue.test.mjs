import { test } from 'node:test';
import assert from 'node:assert/strict';
import { filterDetailGroup, marketplaceNumber, peersFor, selectRoutes, showcase } from './catalogue.ts';

const chat = { provider_id: 1, type_id: 1, type_name: '对话', groups: ['a'] };
const video = { provider_id: 2, type_id: 2, type_name: '视频', groups: ['b'], feature_keys: ['image-to-video'] };
const family = { ...chat, variants: [chat, video] };
const all = { group: 'all', type: null, provider: null, input: null, output: null };
const any = () => true;

test('comparison includes other eligible models in the same type with different brands first', () => {
  const entries = [chat, chat, chat, chat, video, { ...chat, type_id: '1', provider_id: 2 }, chat]
    .map((item, i) => ({...item, model_id: String(i)}));
  const copy = { ...entries[0] };
  const peers = peersFor(entries, [copy, entries[1]], item => item.model_id !== '6');
  assert.deepEqual(peers.map(item => item.model_id), ['2', '5', '3']);
  assert.deepEqual(peersFor(entries, [entries[4]], any), []);
  assert.deepEqual(peersFor(entries, [], any), []);
});

test('The route that matches an input/output pair also supplies the price and group', () => {
  const selection = { ...all, input: 'image', output: 'video' };
  assert.deepEqual(selectRoutes(family, selection, any), [video]);
  assert.deepEqual(selectRoutes(family, { ...selection, group: 'a' }, any), []);
  assert.deepEqual(selectRoutes(family, { ...selection, provider: '1' }, any), []);
  assert.deepEqual(selectRoutes(family, selection, m => m === chat), []);
  assert.deepEqual(selectRoutes(chat, all, any), [chat]);
});
test('Spotlight only features supplied rows and prioritizes different capabilities', () => {
  const other = { ...chat, provider_id: 3 };
  assert.deepEqual(showcase([]), []);
  assert.deepEqual(showcase([chat, other, video]), [chat, video, other]);
});

test('A group multiplier never leaks to plans outside the group', () => {
  assert.deepEqual(filterDetailGroup(family, 'a').variants, [chat]);
  assert.equal(filterDetailGroup(family, 'b'), family);
  assert.equal(filterDetailGroup(family, null), family);
  assert.deepEqual(family.variants, [chat, video]);
});

test('Localized prices preserve sub-cent charges through conversion and discounts', () => {
  const usd = marketplaceNumber('en');
  assert.equal(usd(0.000007), '0.000007');
  assert.equal(usd(0.000007 * .85), '0.00000595');
  assert.equal(usd(.4 * .8), '0.32');
  assert.equal(marketplaceNumber('pt-BR')(.35 * .85), '0,2975');
});
