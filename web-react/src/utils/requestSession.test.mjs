import assert from 'node:assert/strict';
import test from 'node:test';
import axios from 'axios';
import { installSessionGuard } from './requestSession.ts';

function scenario() {
  let token = 'original';
  const calls = [];
  const http = axios.create({
    adapter: config => new Promise((resolve, reject) => calls.push({
      authorization: config.headers.get('authorization'),
      ok: () => resolve({ config, data: 'ok', status: 200 }),
      expired: () => reject(new axios.AxiosError('expired', 'ERR_BAD_REQUEST', config, null, { status: 401, config })),
    })),
  });
  installSessionGuard(http, () => token);
  return { calls, http, switchOrg: () => { token = 'new'; } };
}

test('a request captures the displayed organization immediately and ignores late data after a switch', async () => {
  const { calls, http, switchOrg } = scenario();
  const old = http.post('/orgs/update', {});
  switchOrg();
  const next = http.get('/orgs');
  assert.deepEqual(calls.map(call => call.authorization), ['Bearer original', 'Bearer new']);
  calls[0].ok();
  calls[1].ok();
  await assert.rejects(old, axios.isCancel);
  assert.equal((await next).data, 'ok');
});

test('late 401 is cancelled but a current 401 reaches the expiry handler', async () => {
  const { calls, http, switchOrg } = scenario();
  const old = http.get('/orgs');
  switchOrg();
  calls[0].expired();
  await assert.rejects(old, axios.isCancel);
  const next = http.get('/orgs');
  calls[1].expired();
  await assert.rejects(next, err => !axios.isCancel(err) && err.response.status === 401);
});

test('an explicit organization bootstrap uses the pending identity', async () => {
  const { calls, http } = scenario();
  const pending = http.get('/console/bootstrap', { headers: { authorization: 'Bearer pending' } });
  assert.equal(calls[0].authorization, 'Bearer pending');
  calls[0].ok();
  assert.equal((await pending).data, 'ok');
});
