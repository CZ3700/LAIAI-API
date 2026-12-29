import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
import { byokModels, byokPayload, byokProviders } from './byok.ts';

test('the UI offers only providers supported by both the BYOK list and relay profiles', () => {
  const source = file => readFileSync(new URL('../../../../core/internal/relay/' + file, import.meta.url), 'utf8');
  const profile = source('providers.go');
  const allowed = [...source('byok.go').matchAll(/"([a-z-]+)": true/g)].map(row => row[1]);
  const available = allowed.filter(id => profile.includes('"' + id + '":'));
  assert.deepEqual(Object.keys(byokProviders).sort(), available.sort());
});

test('BYOK rejects blank model lists, trims labels, and delegates default endpoints to the server', () => {
  assert.deepEqual(byokModels('  ,，\n '), []);
  const data = byokPayload({ name: ' Team ', provider: 'openai', api_key: ' example ', models: ' one, two，one\n three' });
  assert.deepEqual(data, { name: 'Team', provider: 'openai', api_key: 'example', base_url: '', models: ['one','two','three'] });
  assert.equal(byokPayload({ ...data, models: 'one', base_url: ' https://example.test ' }).base_url, 'https://example.test');
});
