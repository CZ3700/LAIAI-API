import assert from 'node:assert/strict';
import test from 'node:test';
import { readFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import ts from 'typescript';
import { uiLanguages } from '../../../utils/language.ts';
import {
  defaultUserNavModules, firstEnabledNavPath, navIdFromPath, normalizeUserNavModules,
  resolveNavTitle, userNavModuleDef, canonicalStudioPath, studioDestination,
} from '../components/scheme/userNavModules.ts';

const read = name => readFileSync(new URL(name, import.meta.url), 'utf8');

test('the signed-in menu and admin search match the two studio access levels', () => {
  const menu = {};
  const { outputText } = ts.transpileModule(read('../../../layouts/consoleNavigation.tsx'), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.ReactJSX },
  });
  new Function('exports', 'require', outputText)(menu, createRequire(import.meta.url));
  const paths = (base, support, root) => menu.menuPages(menu.consoleMenu(key => key, base, support, root))
    .map(item => item.key).filter(path => path.includes('playground'));
  assert.deepEqual(paths('', false, false), ['/playground-2026/home']);
  assert.deepEqual(paths('/custom', true, false), []);
  for (const root of [true, false]) {
    assert.deepEqual(paths('/custom', false, root), ['/custom/playground-config']);
  }
  const app = read('../../../App.tsx');
  assert.match(app, /path="\/playground-2026[^"]*"\s+element=\{\s*<RequireAuth adminPath=\{adminPath\}>\s*<Playground2026Shell/);
  assert.equal(app.match(/<PlaygroundConfigPage \/>/g)?.length, 1);
  const parent = app.slice(0, app.indexOf('<PlaygroundConfigPage />')).split('<Route element={<RequireFullAdmin').at(-1);
  assert.match(app, /<RequireFullAdmin adminPath=\{adminPath\} \/>/);
  assert.match(parent, /playground-config/);
  assert.doesNotMatch(app, /<PaymentSettings\b/);
  for (const lang of uiLanguages) {
    const { menu: texts } = JSON.parse(read('../../../locales/' + lang + '.json'));
    assert.ok(texts.playground_2026 && texts.playground_config, lang);
  }
});

test('opening the studio from settings keeps the tab session and consults the draft guard', () => {
  const source = read('admin/StudioSettings.tsx');
  assert.doesNotMatch(source, /target="_blank"/);
  assert.match(source, /if \(await allowDiscard\(\)\) navigate\('\/playground-2026\/home'\)/);
});

test('all server modules are discoverable and share the same default visibility and order', () => {
  const source = read('../../../../../core/internal/playground/schemes.go').split('func DefaultUserNavModules()')[1].split('\n}')[0];
  const defaults = Array.from(source.matchAll(/ID: "([^"]+)", Enabled: (true|false), Title: "([^"]+)"/g),
    ([, id, enabled, title]) => ({ id, enabled: enabled === 'true', title }));
  assert.ok(defaults.length >= 9);
  assert.deepEqual(defaultUserNavModules().map(({ id, enabled }) => ({ id, enabled })),
    defaults.map(({ id, enabled }) => ({ id, enabled })));
  for (const mod of defaults) {
    const def = userNavModuleDef(mod.id);
    assert.equal(navIdFromPath(def.path), mod.id);
    assert.equal(resolveNavTitle(mod, () => 'translated', 'en'), 'translated');
    assert.equal(resolveNavTitle(mod, () => 'translated', 'zh'), 'translated');
  }
});

test('deep links, old links and a disabled first tool land on a usable page', () => {
  const modules = normalizeUserNavModules([
    { id: 'skills', enabled: true, title: '创意' }, { id: 'home', enabled: false },
    { id: 'unknown', enabled: true }, { id: 'skills', enabled: false },
  ]);
  assert.equal(modules[0].id, 'home');
  assert.equal(firstEnabledNavPath(modules), '/playground-2026/skills');
  assert.equal(firstEnabledNavPath(modules.map(item => ({ ...item, enabled: false }))), '/playground-2026/assets/all');
  assert.equal(resolveNavTitle(modules[1], () => 'Skills', 'zh'), '创意');
  assert.equal(resolveNavTitle(modules[1], () => 'Skills', 'en'), 'Skills');
  assert.equal(navIdFromPath('/playground-2026/videos-old'), null);
  assert.equal(navIdFromPath('/playground-2026/workflows/27'), 'workflow');
  assert.equal(navIdFromPath('/playground-2026/images?model=a&view=edit'), 'image_edit');
  assert.equal(canonicalStudioPath('/playground-2026/images/generate'), '/playground-2026/images');
  assert.equal(canonicalStudioPath('/playground-2026/resources/favorites/'), '/playground-2026/assets/favorites');
  assert.equal(canonicalStudioPath('/playground-2026/workflows/27'), '/playground-2026/workflows/27');
});

test('unavailable and invalid studio URLs redirect before consuming a generation handoff', () => {
  const mods = defaultUserNavModules().map(mod => ({...mod, enabled: mod.id !== 'image_edit'}));
  const route = (slug, search = '') => studioDestination('/playground-2026/' + slug, search, mods);
  assert.equal(route('images', '?view=edit').redirect, '/playground-2026/home');
  assert.equal(route('generate-image', '?mid=abc').redirect, '/playground-2026/images?mid=abc');
  assert.equal(route('workflows/51').workflowId, 51);
  assert.equal(route('workflows/51').key, '/playground-2026/workflows');
  assert.equal(route('assets/albums/9').albumId, 9);
  for (const path of ['images/other', 'workflows/01', 'workflows/999999999999999999999', 'assets/albums/-1']) {
    assert.equal(route(path).redirect, '/playground-2026/home', path);
  }
  for (const path of ['chats/uuid-test', 'skills/skill-id', 'video-enhance', 'assets/favorites']) {
    assert.equal(route(path).redirect, undefined, path);
  }
});

test('the nested admin route forwards the dashboard leave hook to Studio drafts', () => {
  const require = createRequire(import.meta.url);
  const { createElement: h } = require('react');
  const { renderToStaticMarkup } = require('react-dom/server');
  const router = require('react-router-dom');
  const { MemoryRouter, Route, Routes, Outlet, useOutletContext } = router;
  const app = read('../../../App.tsx');
  const source = app.slice(app.indexOf('const RequireFullAdmin:'), app.indexOf('const App:'));
  const { outputText } = ts.transpileModule(source, {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022, jsx: ts.JsxEmit.ReactJSX },
  });
  const Guard = new Function('exports', 'require', 'Outlet', 'useOutletContext', 'useAuthStore', 'isFullAdminUser',
    outputText + '\nreturn RequireFullAdmin;')({}, require, Outlet, useOutletContext, () => ({ user: {} }), () => true);
  const leaveCheck = { current: undefined };
  function Draft() {
    assert.equal(useOutletContext()?.leaveCheck, leaveCheck);
    return null;
  }
  renderToStaticMarkup(h(MemoryRouter, null, h(Routes, null,
    h(Route, { element: h(Outlet, { context: { leaveCheck } }) },
      h(Route, { element: h(Guard, { adminPath: 'custom' }) }, h(Route, { index: true, element: h(Draft) }))))));
});
