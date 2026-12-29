import assert from 'node:assert/strict';
import test from 'node:test';

function storage() {
  const data = new Map();
  return {
    getItem: key => data.get(key) ?? null,
    setItem: (key, value) => data.set(key, value),
    removeItem: key => data.delete(key),
  };
}

const teamA = { id: '2', org_id: 1 };
const teamB = { id: '2', org_id: 2 };
let tabId = 0;
async function openTab(tab, shared) {
  for (const [name, value] of [['sessionStorage', tab], ['localStorage', shared]]) {
    Object.defineProperty(globalThis, name, { value, configurable: true });
  }
  return import('./auth.ts?tab=' + ++tabId);
}

test('tab A stays on its own organization after B switches and refreshes', async () => {
  const shared = storage();
  const a = storage();
  const b = storage();
  const first = await openTab(a, shared);
  first.default.getState().setAuth(teamA, 'one');
  const second = await openTab(b, shared);
  second.default.getState().setAuth(teamB, 'two');
  const refreshed = await openTab(a, shared);
  assert.equal(refreshed.default.getState().user.org_id, 1);
  assert.equal(refreshed.currentRequestToken(), 'one');
  refreshed.default.getState().setUser({ ...teamA, name: 'Updated' });
  assert.equal(JSON.parse(shared.getItem('laiai_auth')).user.org_id, 2);
  refreshed.default.getState().logout();
  assert.equal(shared.getItem('token'), 'two');
  assert.equal(a.getItem('laiai_auth'), null);
});

test('a late bootstrap cannot replace the user or organization of a newer view', async () => {
  const { default: session } = await openTab(storage(), storage());
  session.getState().setAuth(teamB, 'two');
  session.getState().setUser(teamA);
  assert.deepEqual(session.getState().user, teamB);
  session.getState().setUser({ id: '3', org_id: 2 });
  assert.deepEqual(session.getState().user, teamB);
  session.getState().setUser({ ...teamB, name: 'Correct' });
  assert.equal(session.getState().user.name, 'Correct');
});

test('a tab-only sign-in survives organization changes and leaves shared preferences alone', async () => {
  const shared = storage();
  const tab = storage();
  const { default: session } = await openTab(tab, shared);
  session.getState().setAuth(teamA, 'persistent');
  session.getState().setAuth(teamB, 'session-only', true);
  session.getState().setAuth(teamA, 'switched');
  assert.equal(shared.getItem('token'), 'persistent');
  assert.equal(tab.getItem('token'), 'switched');
  session.getState().logout();
  assert.equal(shared.getItem('token'), 'persistent');
  assert.equal(tab.getItem('token'), null);
});

test('legacy tab-only records are not paired with a different shared profile', async () => {
  const shared = storage();
  const tab = storage();
  shared.setItem('laiai_auth', JSON.stringify({ user: teamB, token: 'two' }));
  tab.setItem('token', 'one');
  const { default: session } = await openTab(tab, shared);
  assert.equal(session.getState().token, 'one');
  assert.equal(session.getState().user, null);
});

test('blocked browser storage keeps the in-memory view usable without storing a tab-only session elsewhere', async () => {
  const blocked = new Proxy({}, { get() { throw new Error('Unavailable'); } });
  const shared = storage();
  const { default: session } = await openTab(blocked, shared);
  session.getState().setAuth(teamA, 'tab', true);
  session.getState().setUser({ ...teamA, name: 'Test' });
  assert.equal(session.getState().token, 'tab');
  assert.equal(shared.getItem('token'), null);
  session.getState().logout();
  assert.equal(session.getState().user, null);
});

test('sign-out cannot silently reopen another team on reload', async () => {
  const shared = storage();
  const a = storage();
  const { default: first } = await openTab(a, shared);
  first.getState().setAuth(teamA, 'one');
  shared.setItem('laiai_auth', JSON.stringify({ user: teamB, token: 'two' }));
  first.getState().logout();
  const { default: refresh } = await openTab(a, shared);
  assert.equal(refresh.getState().isLoggedIn, false);
  const { default: fresh } = await openTab(storage(), shared);
  assert.deepEqual(fresh.getState().user, teamB);
});

test('malformed tab data does not fall through to a different shared user', async () => {
  const shared = storage();
  shared.setItem('laiai_auth', JSON.stringify({ user: teamB, token: 'two' }));
  const tab = storage();
  tab.setItem('laiai_auth', '{');
  const { default: first } = await openTab(tab, shared);
  assert.equal(first.getState().isLoggedIn, false);
});
