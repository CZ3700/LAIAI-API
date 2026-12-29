type Override = Partial<Record<'priority' | 'weight' | 'status' | 'rpm_limit', number>>;

interface TargetConfig {
  sub_channels?: (string | number)[];
  upstream_overrides?: Record<string, Override> | null;
  ha_model_mapping?: Record<string, Record<string, string>> | null;
}

export function selectedTargetIds(config: TargetConfig) {
  const ids = Array.isArray(config.sub_channels) ? config.sub_channels.map(Number) : [];
  return [...new Set(ids.filter(id => Number.isSafeInteger(id) && id > 0))];
}

export function updateTargetStatus(config: TargetConfig, id: number, enabled: boolean) {
  const overrides = { ...config.upstream_overrides };
  const entry = { ...overrides[id] };
  if (enabled) delete entry.status;
  else entry.status = 0;
  if (Object.keys(entry).length) overrides[id] = entry;
  else delete overrides[id];
  return { ...config, upstream_overrides: overrides };
}

function targetSettings(config: TargetConfig, id: number) {
  const entry = config.upstream_overrides?.[id];
  const aliases = config.ha_model_mapping ?? {};
  const model_mapping = Object.fromEntries(
    Object.keys(aliases).sort().filter(model => aliases[model]?.[id]).map(model => [model, aliases[model][id]]),
  );
  return {
    ...(entry?.priority != null && { priority: entry.priority }),
    ...(entry?.weight != null && { weight: entry.weight }),
    status: entry?.status === 0 ? 0 : 1,
    rpm_limit: entry?.rpm_limit ?? 0,
    model_mapping,
  };
}

// Explicit before/after values prevent an unrelated edit from activating a
// disabled upstream. Stable alias order also keeps untouched targets out.
export function targetChanges(previous: TargetConfig, next: TargetConfig) {
  return selectedTargetIds(next).flatMap(config_id => {
    const before = targetSettings(previous, config_id);
    const after = targetSettings(next, config_id);
    return JSON.stringify(before) === JSON.stringify(after) ? [] : [{ config_id, before, after }];
  });
}

type StoredChannel = { preset_id?: number | null; provider_type: string; base_url: string };
export type ChannelSource = 'ha' | 'preset' | 'direct' | 'volcengine' | 'comfyui' | 'unbound';

export function channelSource(channel: StoredChannel): ChannelSource {
  if (channel.provider_type === 'high_availability_group') return 'ha';
  if (channel.preset_id) return 'preset';
  if (channel.provider_type === 'volcengine' || channel.provider_type === 'comfyui') return channel.provider_type;
  return channel.base_url?.trim() ? 'direct' : 'unbound';
}

// Existing direct channels predate upstream presets. Keeping one is an
// edit-only operation and must never authorize a new destination.
export function canRetainDirect(
  saved: StoredChannel | null,
  provider: string,
  preset: number | null,
  url: string,
) {
  return !!saved && channelSource(saved) === 'direct' && !preset &&
    url === saved.base_url && saved.provider_type === provider;
}
