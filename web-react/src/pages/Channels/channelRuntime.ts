// Match the key precedence in relay/types.go. A channel PATCH merges supplied
// keys. Null clears a key and omissions keep unrelated provider configuration.
const aliases = {
  max_concurrent: ['max_concurrent_streams', 'concurrency_limit'],
  first_byte_timeout: ['first_byte_timeout_seconds'],
  stream_chunk_idle_timeout: ['stream_chunk_idle_seconds'],
  stream_max_duration: ['stream_max_duration_seconds'],
};

export type LimitName = keyof typeof aliases;
export const limitNames = Object.keys(aliases) as LimitName[];
type Limits = Partial<Record<LimitName, string>>;
type Config = Record<string, unknown>;
const durationUnits: Record<string, number> = { h: 3600, m: 60, s: 1, ms: 1e-3, us: 1e-6, 'µs': 1e-6, 'μs': 1e-6, ns: 1e-9 };
const seconds = /^\d+(?:\.\d{1,9})?$/;

export function validLimit(key: LimitName, raw = '') {
  const value = raw.trim();
  if (!value) return true;
  if (key === 'max_concurrent') {
    return /^\d+$/.test(value) && Number(value) > 0 && Number(value) <= 2147483647;
  }
  const duration = seconds.test(value) ? value + 's' : value;
  const part = /(\d+(?:\.\d{1,9})?)(ms|us|µs|μs|ns|s|m|h)/y;
  let total = 0;
  while (part.lastIndex < duration.length) {
    const match = part.exec(duration);
    if (!match) return false;
    total += Number(match[1]) * durationUnits[match[2]];
  }
  return total >= 1e-9 && total <= 9223372036;
}

export function readLimits(config: Config): Limits {
  const fields: Limits = {};
  for (const key of limitNames) {
    const values = [key, ...aliases[key]].map(name => String(config[name] ?? '').trim());
    fields[key] = values.find(v => v && validLimit(key, v)) ?? '';
  }
  return fields;
}

export function limitPatch(original: Config, fields: Limits = {}) {
  const before = readLimits(original);
  const change: Config = {};
  for (const key of limitNames) {
    const value = fields[key]?.trim();
    if (value === undefined || value === before[key]) continue;
    for (const alias of [key, ...aliases[key]]) {
      if (Object.hasOwn(original, alias)) change[alias] = null;
    }
    if (value) {
      change[key] = key === 'max_concurrent' ? Number(value) : seconds.test(value) ? value + 's' : value;
    }
  }
  return change;
}

export function selectRules<T extends { id: number; is_active?: number | boolean }>(rules: T[], label: (rule: T) => string) {
  return rules.map(rule => ({
    value: rule.id, label: label(rule), disabled: rule.is_active === 0 || rule.is_active === false,
  }));
}

type AliasMap = Record<string, string>;

export function setAlias(old: AliasMap, model: string, value: string) {
  const next = { ...old };
  if (value.trim()) next[model] = value;
  else delete next[model];
  return next;
}

export function setTargetAlias(old: Record<string, AliasMap>, model: string, id: string, value: string) {
  const aliases = setAlias(old[model] ?? {}, id, value);
  const next = { ...old };
  if (Object.keys(aliases).length) next[model] = aliases;
  else delete next[model];
  return next;
}
