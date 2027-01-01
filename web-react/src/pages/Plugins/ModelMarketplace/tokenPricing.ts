import { cachePrices, supportsWebSearch } from '../../Models/billingContract.ts';
import { decimal } from './modelPricing.ts';

type Fields = Record<string, unknown>;
type Rate = { label: string; price: number; compact?: string; resolution?: string; when?: string };
type Section = { rows: Rate[]; limit?: { input: number; output: number } };
type Range = { label: string; min: number; max: number };

function fields(value: unknown): Fields {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Fields : {};
}

function addRate(rows: Rate[], label: string, value: unknown, compact?: string) {
  const price = decimal(value);
  if (price !== null) rows.push({ label, price, compact });
}

function cacheRows(billing: Fields, ext: Fields, tier?: Fields) {
  const rule = billing.billing_rule;
  const claude = rule === 'claude' || (rule === 'standard' &&
    (Number(billing.claude_cache_creation_rate) > 0 || Number(billing.claude_cache_read_rate) > 0));
  const rows: Rate[] = [];
  let { readRate, write5m, write1h } = cachePrices(billing, ext, claude);
  if (tier) readRate = decimal(tier.cached_rate) ?? 0;
  if (rule !== 'kimi_chat' && !claude) {
    const standard = !rule || rule === 'standard';
    write5m = decimal(tier ? tier.cache_write_rate : standard ? ext.cache_write_rate : null) ?? 0;
    // Token settlement prioritizes a tier's one-hour price, then the rule,
    // then twice the five-minute rate when the requested TTL is one hour.
    write1h = decimal(tier?.cache_write_1h_rate) || decimal(ext.cache_write_1h_rate) || write5m * 2;
  }
  if (readRate > 0) addRate(rows, 'cache_read_short', readRate);
  if (write5m > 0) addRate(rows, write1h ? 'cache_write_5m_short' : 'cache_write_short', write5m);
  if (write1h > 0) addRate(rows, 'cache_write_1h_short', write1h);
  return rows;
}

const doubaoExtras = {
  audio_prompt_rate: 'audio_input', cached_rate: 'cache_read_short', audio_cached_rate: 'audio_cache',
  fast_prompt_rate: 'low_latency_prompt', fast_completion_rate: 'low_latency_completion',
  fast_cached_rate: 'low_latency_cache', fast_audio_prompt_rate: 'low_latency_audio_prompt',
  fast_audio_cached_rate: 'low_latency_audio_cache',
};

function tierSection(billing: Fields, ext: Fields, tier: Fields): Section {
  const rows: Rate[] = [];
  addRate(rows, 'text_input', tier.prompt_rate ?? 0, 'input');
  addRate(rows, 'text_output', tier.completion_rate ?? 0, 'output');
  if (billing.billing_rule === 'doubao_chat') {
    for (const [field, label] of Object.entries(doubaoExtras)) {
      if (Number(tier[field]) > 0) addRate(rows, label, tier[field]);
    }
  } else {
    rows.push(...cacheRows(billing, ext, tier));
  }
  return {
    rows,
    limit: { input: decimal(tier.max_prompt_tokens) ?? 0, output: decimal(tier.max_completion_tokens) ?? 0 },
  };
}

const gptItems = [
  ['input_text', 'input_text', 'input_text_short'],
  ['cached_input_text', 'input_text_cache', 'cached_input_text_short'],
  ['input_image', 'input_image', 'input_image_short'],
  ['cached_input_image', 'input_image_cache', 'cached_input_image_short'],
  ['output_image', 'output_image', 'output_image_short'],
];

function tokenRows(billing: Fields, ext: Fields) {
  const rows: Rate[] = [];
  const rule = billing.billing_rule;
  if (rule === 'gpt_billing') {
    const config = fields(ext.gpt_config);
    for (const [field, label, compact] of gptItems) {
      const item = fields(config[field]);
      if (item.enabled === true) addRate(rows, label, item.rate, compact);
    }
    return rows;
  }
  if (rule === 'multimodal') {
    addRate(rows, 'text_input', billing.prompt_rate, 'text_prompt_short');
    addRate(rows, 'image_input', decimal(ext.image_prompt_rate) ?? billing.prompt_rate, 'image_prompt_short');
    addRate(rows, 'text_output', billing.completion_rate, 'text_completion_short');
    addRate(rows, 'image_output', decimal(ext.image_completion_rate) ?? billing.completion_rate, 'image_completion_short');
    return rows;
  }
  let branches: string[] = [];
  if (rule === 'seedance2.0') {
    const videoChoices = { with_video: 'with_input_video', without_video: 'without_input_video' };
    branches = Object.values(videoChoices);
    for (const [resolution, tier] of Object.entries(fields(ext.resolution_rates))) {
      for (const [field, label] of Object.entries(videoChoices)) {
        const price = decimal(fields(tier)[field]);
        if (price !== null) rows.push({ label, resolution, price, compact: 'starts_at' });
      }
    }
  } else if (rule === 'seedance1.5pro') {
    branches = ['with_audio', 'without_audio'];
    addRate(rows, 'with_audio', ext.audio_rate, 'starts_at');
    addRate(rows, 'without_audio', ext.base_rate, 'starts_at');
  } else if (rule === 'seedance1.0') {
    branches = ['online', 'offline'];
    addRate(rows, 'online', ext.online_rate, 'starts_at');
    addRate(rows, 'offline', ext.offline_rate, 'starts_at');
  }
  if (branches.length && rows.length) {
    // Seedance 2 can borrow another resolution's rate for the same choice.
    // Only a completely missing branch falls back to the base token rates.
    const when = branches.find(branch => !rows.some(row => row.label === branch));
    if (when) {
      const multiplier = when === 'offline' ? decimal(ext.offline_discount) ?? 0.5 : 1;
      for (const [label, field] of [['input', 'prompt_rate'], ['output', 'completion_rate']]) {
        const price = decimal(billing[field]);
        if (price !== null) rows.push({ label, when, price: price * multiplier });
      }
    }
  } else {
    addRate(rows, 'input', billing.prompt_rate);
    addRate(rows, 'output', billing.completion_rate);
  }
  rows.push(...cacheRows(billing, ext));
  return rows;
}

// Build both views from the same rates. Keep a zero lower bound in a paid
// range so the first tier is visible without implying the entire model is free.
export function tokenPricing(billing: Fields, ext: Fields, tiers: Fields[]) {
  const rule = String(billing.billing_rule ?? '');
  const tiered = rule === 'tiered' || rule === 'doubao_chat';
  const sections: Section[] = tiered && tiers.length
    ? tiers.map(tier => tierSection(billing, ext, fields(tier)))
      .sort((a, b) => (a.limit?.input || Infinity) - (b.limit?.input || Infinity))
    : [{ rows: tokenRows(billing, ext) }];
  const ranges = new Map<string, Range>();
  for (const section of sections) {
    for (const row of section.rows) {
      const label = row.compact || row.label;
      const previous = ranges.get(label);
      if (previous) {
        previous.min = Math.min(previous.min, row.price);
        previous.max = Math.max(previous.max, row.price);
      } else ranges.set(label, { label, min: row.price, max: row.price });
    }
  }
  const searchRate = supportsWebSearch(String(billing.billing_type), rule) ? decimal(ext.web_search_rate) ?? 0 : 0;
  const summary = Array.from(ranges.values()).filter(item => item.max > 0);
  const free = ranges.size > 0 && !summary.length && !searchRate;
  return { sections, summary, searchRate, free, disabled: rule === 'gpt_billing' && !ranges.size };
}

// Cards use the original two/three-line summary. Additional tier and cache
// prices stay in the detailed table, even when the first tier is free.
export function tokenCardPrices({ sections, summary }: ReturnType<typeof tokenPricing>) {
  const first = sections[0];
  if (first?.limit) {
    // A free introductory tier must not hide the first billable tier or
    // mix its input price with the output price of another tier.
    for (const section of sections) {
      const rates = section.rows.flatMap(row =>
        row.compact && row.price > 0 ? [{ label: row.compact, price: row.price }] : []);
      if (rates.length) return rates;
    }
  }
  const options = first?.rows.filter(row => row.compact === 'starts_at' && row.price > 0);
  if (options?.length) return [{ label: 'starts_at', price: Math.min(...options.map(row => row.price)) }];
  return summary.map(({ label, min, max }) => ({ label, price: min || max }));
}

export function tokenDetailLabel(row: Rate, tiered: boolean) {
  if (tiered && row.label === 'cache_read_short') return 'cache_read';
  if (tiered && row.label === 'cache_write_short') return 'cache_write';
  if (row.resolution && row.label === 'with_input_video') return 'with_video_short';
  if (row.resolution && row.label === 'without_input_video') return 'without_video_short';
  return row.label;
}
