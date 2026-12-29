import type { TFunction } from 'i18next';

// The console uses the version it displayed. A refresh must never silently
// turn a stale reset into permission to clear a newer failure.
export interface Circuit {
  config_id: number;
  is_melted: boolean;
  is_demoted: boolean;
  remaining_seconds: number;
  revision: number;
  source: 'local' | 'redis';
  observed_at: string;
  probing: boolean;
}

export interface ChannelCircuits {
  channel_id: number;
  channel_meltdown: Circuit;
  sub_channels: Circuit[];
}

export type CircuitMap = Partial<Record<number, ChannelCircuits>>;

function validCircuit(state: Circuit) {
  return state && Number.isSafeInteger(state.config_id) && state.config_id >= 0
    && Number.isSafeInteger(state.revision) && state.revision >= 0
    && Number.isSafeInteger(state.remaining_seconds) && state.remaining_seconds >= 0
    && typeof state.is_melted === 'boolean' && typeof state.is_demoted === 'boolean'
    && typeof state.probing === 'boolean'
    && (state.source === 'redis' || state.source === 'local')
    && Number.isFinite(Date.parse(state.observed_at));
}

export function indexCircuits(rows: ChannelCircuits[]): CircuitMap {
  const map: CircuitMap = {};
  if (!Array.isArray(rows)) return map;
  for (const row of rows) {
    if (!row || !Number.isSafeInteger(row.channel_id) || row.channel_id <= 0) continue;
    if (!validCircuit(row.channel_meltdown) || !Array.isArray(row.sub_channels)) continue;
    if (!row.sub_channels.every(s => validCircuit(s) && s.config_id > 0)) continue;
    if (new Set(row.sub_channels.map(s => s.config_id)).size !== row.sub_channels.length) continue;
    map[row.channel_id] = row;
  }
  return map;
}

export function circuitObservation(t: TFunction, row?: ChannelCircuits, locale?: string) {
  if (!row) return t('ui_channels.circuit_unknown');
  const { source, observed_at } = row.channel_meltdown;
  return `${source === 'redis' ? 'Redis' : t('ui_channels.local_node')} · ${new Date(observed_at).toLocaleTimeString(locale)}`;
}

export function openCircuits(row?: ChannelCircuits): Circuit[] {
  if (!row) return [];
  return [row.channel_meltdown, ...row.sub_channels].filter(s => s.is_melted);
}

export function circuitAction(t: TFunction, row?: ChannelCircuits) {
  return row && (row.channel_meltdown.is_melted || row.sub_channels.some(s => s.is_melted))
    ? t('ui_channels.reset_open') : t('ui_channels.refresh_circuit');
}

export function resetBody(row: ChannelCircuits, state: Circuit) {
  // The endpoint addresses a parent by zero, even if it has a preset.
  return {
    config_id: state === row.channel_meltdown ? 0 : state.config_id,
    expected_revision: state.revision,
  };
}

export interface ResetResult {
  reset: boolean;
  revision: number;
  cleared_count: number;
}

export function clearedCount(result: ResetResult, previous: number) {
  if (result?.reset !== true || !Number.isSafeInteger(result.revision) || result.revision <= previous
    || (result.cleared_count !== 0 && result.cleared_count !== 1)) {
    throw new Error('Invalid circuit reset response');
  }
  return result.cleared_count;
}
