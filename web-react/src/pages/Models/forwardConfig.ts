type Fields = Record<string, unknown>;

export function forwardPayload(fields: Fields, config: Fields) {
  const raw = fields.category;
  const category = Array.isArray(raw) ? raw[0] : raw;
  return {
    name: String(fields.name ?? '').trim(),
    rule_type: String(fields.rule_type ?? '').trim(),
    category: String(category || '聊天'),
    description: String(fields.description ?? '').trim(),
    sort_order: Number(fields.sort_order) || 0,
    is_active: fields.is_active ? 1 : 0,
    config_json: JSON.stringify(config, null, 2),
  };
}

export function nextRuleName(name: string, existing: string[], suffix: string) {
  const names = new Set(existing);
  const last = name.lastIndexOf(' (');
  const base = last >= 0 && name.endsWith(')') &&
    name.slice(last + 2, -1).replace(/\s+\d+$/, '') === suffix ? name.slice(0, last) : name;
  let candidate = base + ' (' + suffix + ')';
  for (let n = 2; names.has(candidate); n++) candidate = base + ' (' + suffix + ' ' + n + ')';
  return candidate;
}

export const authTypes = ['bearer', 'token', 'x-api-key', 'x-goog-api-key', 'query_key', 'key',
  'jimeng', 'tencent_vod', 'tencent_mps', 'volcengine_tts'];

type Rewrite = { old?: string; new?: string };
const isObject = (value: unknown): value is Fields => typeof value === 'object' && value !== null && !Array.isArray(value);

export function rewriteList(config: Fields): Rewrite[] {
  if (Array.isArray(config.path_rewrites) && config.path_rewrites.length) return config.path_rewrites.filter(isObject);
  return isObject(config.path_rewrite) ? [config.path_rewrite] : [];
}

export function updateRewrite(config: Fields, index: number, patch?: Rewrite): Fields {
  const pairs = rewriteList(config);
  if (patch) pairs[index] = { ...pairs[index], ...patch };
  else pairs.splice(index, 1);
  const next = { ...config };
  delete next.path_rewrite;
  delete next.path_rewrites;
  if (pairs.length === 1 && !config.path_rewrites) next.path_rewrite = pairs[0];
  else if (pairs.length) next.path_rewrites = pairs;
  return next;
}

export function applyProtocol(config: Fields, preset: Fields): Fields {
  const next = { ...config };
  for (const field of ['auth_type', 'target_type', 'path_rewrite', 'path_rewrites', 'path_accept', 'path_passthrough']) {
    delete next[field];
  }
  return { ...next, ...preset };
}

// Mirror forward.ValidatePathTemplate. The server always validates the final JSON.
function validPath(path: unknown): boolean {
  if (typeof path !== 'string') return false;
  const value = path.trim();
  return !value.includes('://') && !value.startsWith('//') && !value.includes('\\') &&
    !value.split('?')[0].split('/').includes('..');
}

export function routingIssue(config: Fields): string | undefined {
  const auth = String(config.auth_type ?? '').trim().toLowerCase();
  if (auth && !authTypes.includes(auth)) return 'auth_type';
  for (const key of ['poll_path', 'cancel_path']) {
    if (config[key] != null && !validPath(config[key])) return key;
  }
  for (const key of ['path_accept', 'path_passthrough']) {
    const list = config[key];
    if (list != null && (!Array.isArray(list) || list.some(item => !validPath(item)))) return key;
  }
  if (config.path_rewrite != null && !isObject(config.path_rewrite)) return 'path_rewrite';
  const routes = config.path_rewrites;
  if (routes != null && (!Array.isArray(routes) || routes.some(entry => !isObject(entry)))) return 'path_rewrites';
  if (rewriteList(config).some(pair => !(pair.old || pair.new) || !validPath(pair.old ?? '') || !validPath(pair.new ?? ''))) {
    return Array.isArray(routes) && routes.length ? 'path_rewrites' : 'path_rewrite';
  }
}
