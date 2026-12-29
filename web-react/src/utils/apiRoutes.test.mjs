import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import test from 'node:test';
import ts from 'typescript';

const root = new URL('../', import.meta.url);
const server = new URL('../../core/internal/server/', root);
const read = (dir, file) => readFileSync(new URL(file, dir), 'utf8');
const verbs = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE'];

// Only the two built-in console routers. Vendor endpoints, media links and
// optional external plugins are not APIs provided by this binary.
function registeredRoutes() {
  const routes = new Set();
  for (const file of ['server.go', 'v1compat_routes.go']) {
    const groups = new Map([['r', '']]);
    for (const line of read(server, file).split('\n')) {
      const group = /^\s*(\w+) := (\w+)\.Group\("([^"]*)"/.exec(line);
      if (group && groups.has(group[2])) groups.set(group[1], groups.get(group[2]) + group[3]);
      const route = /^\s*(\w+)\.(GET|POST|PUT|PATCH|DELETE)\("([^"]+)"/.exec(line);
      if (!route || !groups.has(route[1])) continue;
      const path = (groups.get(route[1]) + route[3]).replace(/\/:\w+/g, '/:');
      routes.add(route[2] + ' ' + path);
    }
  }
  return routes;
}

const routes = registeredRoutes();

function matches(method, url) {
  const parts = url.split('/');
  return [...routes].some(route => {
    const [verb, path] = route.split(' ');
    if (method !== verb) return false;
    const pattern = path.split('/');
    return parts.length === pattern.length && pattern.every((part, i) =>
      (part === ':' && parts[i]) || part === parts[i] || parts[i] === '*');
  });
}

test('the two API prefixes, path depth and HTTP methods are not interchangeable', () => {
  assert.ok(matches('GET', '/api/admin/users/1/wallet-details'));
  assert.ok(matches('GET', '/api/v1/channels'));
  assert.ok(!matches('GET', '/api/v1/admin/users/1/wallet-details'));
  assert.ok(!matches('POST', '/api/admin/users/*/wallet-details'));
  assert.ok(!matches('GET', '/api/v1/channels/*/test'));
});

test('literal request paths in the React app have matching Go routes', () => {
  const missing = [];
  const external = [];
  for (const file of readdirSync(root, { recursive: true })) {
    if (!/\.tsx?$/.test(file)) continue;
    const code = read(root, file);
    if (!/\b(request|coreApi|fetch|axios)\b/.test(code)) continue;
    const tree = ts.createSourceFile(file, code, ts.ScriptTarget.Latest, true);
    function inspect(node) {
      if (ts.isCallExpression(node)) checkCall(node);
      ts.forEachChild(node, inspect);
    }
    function checkCall(node) {
      const [client, operation] = node.expression.getText(tree).split('.');
      const [arg, options] = node.arguments;
      if (!arg || !['request', 'coreApi', 'fetch', 'axios'].includes(client)) return;
      const verb = client === 'fetch'
        ? options?.getText(tree).match(/method:\s*['"](\w+)['"]/)?.[1]?.toUpperCase() ?? 'GET'
        : operation?.toUpperCase();
      if (!verbs.includes(verb)) return;
      let path;
      if (ts.isStringLiteralLike(arg)) path = arg.text;
      else if (ts.isTemplateExpression(arg)) {
        path = arg.head.text + arg.templateSpans.map(span => '*' + span.literal.text).join('');
      } else return;
      if (!path.startsWith('/')) return;
      const prefix = client === 'request' ? '/api/v1' : client === 'coreApi' ? '/api' : '';
      const url = prefix + path.split('?')[0];
      if (!url.startsWith('/api/') || matches(verb, url)) return;
      if (url.startsWith('/api/v1/plugins/comfyui_bridge/')) {
        external.push(verb + ' ' + url);
        return;
      }
      const { line } = tree.getLineAndCharacterOfPosition(node.getStart(tree));
      missing.push(file + ':' + (line + 1) + ' ' + verb + ' ' + url);
    }
    inspect(tree);
  }
  assert.deepEqual(missing, []);
  if (external.length) {
    assert.ok(external.every(call => /^GET \/api\/v1\/plugins\/comfyui_bridge\/(servers|dispatch-rules)$/.test(call)));
    assert.doesNotMatch(read(server, 'v1compat_settings.go'), /"name":\s*"comfyui_bridge"/);
  }
});

test('finite paths built from screen actions and role-specific routes exist', () => {
  const v1 = {
    GET: ['logs', 'task_logs', 'logs/export', 'task_logs/export', 'support/logs', 'support/task_logs',
      'logs/:/detail', 'task_logs/:/detail', 'support/logs/:/detail', 'support/task_logs/:/detail',
      'users/:/kyc', 'users/:/coupons', 'plugins/docs-api/docs', 'plugins/docs-api/docs/:',
      'plugins/docs-api/public/tree', 'plugins/docs-api/public/docs/:'],
    POST: ['auth/login', 'auth/init-admin', 'auth/2fa', 'settings/storage/test', 'settings/storage/buckets',
      'models/:/relist', 'models/:/unlist', 'models/:/copy', 'users/:/coupons/redeem', 'users/:/kyc',
      'users/:/kyc/:/default', 'redemptions/:/refund-balance', 'redemptions/:/revoke-voucher',
      'plugins/docs-api/docs', 'plugins/docs-api/docs/import-default', 'plugins/docs-api/docs/clear-all',
      'plugins/docs-api/docs/translate'],
    PUT: ['models/:', 'users/:/kyc/:', 'plugins/docs-api/docs/:', 'plugins/docs-api/docs/:/default-expanded'],
    DELETE: ['models/:', 'users/:/kyc/:', 'plugins/docs-api/docs/:'],
  };
  for (const catalog of ['model-providers', 'model-types', 'model-api-providers', 'channel-categories']) {
    v1.GET.push(catalog);
    v1.POST.push(catalog);
    v1.PUT.push(catalog + '/:');
    v1.DELETE.push(catalog + '/:');
  }
  const core = {
    GET: ['org/notify-settings', 'tickets', 'admin/tickets'],
    PUT: ['org/notify-settings'],
    POST: ['me/2fa/setup', 'me/2fa/enable', 'me/2fa/disable', 'me/2fa/backup-codes'],
  };
  for (const [prefix, endpoints] of [['/api/', core], ['/api/v1/', v1]]) {
    for (const [method, paths] of Object.entries(endpoints)) {
      for (const path of paths) assert.ok(routes.has(method + ' ' + prefix + path), method + ' ' + prefix + path);
    }
  }
});
