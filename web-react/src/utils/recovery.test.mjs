import test from 'node:test';
import assert from 'node:assert/strict';
import { recoverRoute, chunkFailure } from './recovery.ts';
import { preferenceCache } from './preferences.ts';

function localStore() {
  const store = new Map();
  return {
    getItem: key => store.get(key) ?? null,
    setItem: (key, value) => { store.set(key, value); },
    removeItem: key => { store.delete(key); },
  };
}
const failed = new Error('Failed to fetch dynamically imported module: /assets/app-123.js');
const scope = () => {
  const reloads = [];
  return {
    location: { pathname: '/home/models', reload: () => reloads.push(1) },
    navigator: { onLine: true }, sessionStorage: localStore(), reloads,
  };
};

test('one retry for a stale build, even when both Vite and a route boundary receive the failure', () => {
  const page = scope();
  assert.equal(recoverRoute(failed, page), true);
  assert.equal(recoverRoute(failed, page), false);
  assert.equal(recoverRoute(new Error('Unable to preload CSS for /assets/new.css'), page), false);
  assert.deepEqual(page.reloads, [1]);
});
test('recognizes browser chunk failures, leaves runtime errors and offline tabs alone', () => {
  assert.equal(chunkFailure(new TypeError('Importing a module script failed.')), true);
  assert.equal(chunkFailure(new Error('error loading dynamically imported module')), true);
  for (const message of ['Invalid hook call', 'useSyncExternalStore', 'Load failed', 'Network Error', '']) {
    assert.equal(chunkFailure(new Error(message)), false);
  }
  const page = scope();
  page.navigator.onLine = false;
  assert.equal(recoverRoute(failed, page), false);
  page.navigator.onLine = true;
  assert.equal(recoverRoute(failed, page), true);
});
test('restricted WebViews can use preferences in memory but cannot auto-refresh in a loop', () => {
  const denied = () => { throw new Error('storage denied'); };
  const page = scope();
  Object.defineProperty(page, 'sessionStorage', { get: denied });
  assert.equal(recoverRoute(failed, page), false);
  assert.equal(page.reloads.length, 0);
  const preferences = preferenceCache(denied);
  assert.equal(preferences.getItem('lang'), null);
  preferences.setItem('lang', 'vi');
  assert.equal(preferences.getItem('lang'), 'vi');
  preferences.removeItem('lang');
  assert.equal(preferences.getItem('lang'), null);
});
test('when storage is full, recent preferences override stale disk values', () => {
  const store = localStore();
  store.setItem('lang', 'zh');
  store.setItem = () => { throw new Error('quota'); };
  const prefs = preferenceCache(() => store);
  prefs.setItem('lang', 'ja');
  assert.equal(prefs.getItem('lang'), 'ja');
  prefs.removeItem('lang');
  assert.equal(prefs.getItem('lang'), null);
});
