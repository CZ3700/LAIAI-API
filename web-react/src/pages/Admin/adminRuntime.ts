type Settings = Record<string, string>;

function isSecretField(key: string) {
  return key === 'smtp_password' || key.endsWith('_client_secret');
}

/** The native admin API returns a flat string map. Keep only this form's fields. */
export function extractSettings(response: { settings?: Settings }, fields: readonly string[]): Settings {
  const source = response?.settings;
  if (!source || fields.some((field) => typeof source[field] !== 'string')) {
    throw new Error('Incomplete admin settings');
  }
  return Object.fromEntries(fields.map((field) => [field, isSecretField(field) ? '' : source[field]]));
}

export function buildSettingsPatch(
  values: Record<string, unknown>, fields: readonly string[], initial?: Settings,
): Settings {
  const patch: Settings = {};
  for (const field of fields) {
    if (values[field] === undefined) continue;
    const value = String(values[field] ?? '');
    if (isSecretField(field)) {
      if (value.trim()) patch[field] = value;
    } else if (initial?.[field]?.trim() !== value.trim()) {
      patch[field] = value.trim();
    }
  }
  return patch;
}

export function settingsUpdated(response: { updated?: number }, patch: Settings) {
  const expected = Object.keys(patch).length;
  return expected > 0 && response?.updated === expected;
}

export function oauthRedirectUri(host: string, provider: string) {
  return `https://${host}/api/auth/oauth/${provider}/callback`;
}

export function isValidCnyRate(value: string) {
  const rate = value.trim();
  return !rate || (/^(0|[1-9]\d*)(\.\d{1,8})?$/.test(rate) && Number(rate) >= 0.01 && Number(rate) <= 100);
}

export function isChannelConfigValid(response: { ok?: boolean } | null) {
  return response?.ok === true;
}

export function parseChannelConfig(text?: string): Settings | undefined {
  if (!text?.trim()) return undefined;
  const value = JSON.parse(text);
  if (!value || typeof value !== 'object' || Array.isArray(value) ||
    Object.keys(value).length === 0 || Object.values(value).some((v) => typeof v !== 'string')) {
    throw new Error('Expected non-empty object with string values');
  }
  return value;
}

export interface AnnouncementForm {
  title: string;
  content: string;
  is_active: boolean;
  is_pinned: boolean;
  is_popup: boolean;
  sort_order: number;
}

export function announcementPayload(values: AnnouncementForm) {
  const title = values.title.trim();
  const text = values.content.replace(/<[^>]*>|&nbsp;/gi, '').trim();
  if (!title || (!text && !/<(?:img|video)\b/i.test(values.content)) || !Number.isSafeInteger(values.sort_order)) {
    throw new Error('Invalid announcement');
  }
  return {
    title,
    content: values.content,
    is_active: Number(values.is_active),
    is_pinned: Number(values.is_pinned),
    is_popup: Number(values.is_popup),
    sort_order: values.sort_order,
  };
}

export function isValidCurrencyIds(input: string) {
  const list = input.trim();
  if (!list) return true;
  if (list.length > 4096) return false;
  return list.split(',').every((item) => {
    const id = item.trim();
    return /^[1-9]\d{0,19}$/.test(id) && BigInt(id) <= 18446744073709551615n;
  });
}

const channelExamples: Record<string, readonly string[]> = {
  stripe: ['secret_key', 'webhook_secret'],
  epay: ['pid', 'key', 'api_url'],
  crypto: ['processor', 'api_base', 'api_key', 'webhook_secret'],
  webhook: ['api_base_url', 'webhook_secret', 'create_path', 'pay_url_extract'],
  custom: ['create_url', 'webhook_secret', 'create_body', 'pay_url_path'],
  paypal: ['client_id', 'client_secret', 'webhook_id'],
};

export const channelProtocols = Object.keys(channelExamples);

export function paymentConfigExample(protocol: string) {
  return JSON.stringify(Object.fromEntries((channelExamples[protocol] ?? []).map((name) => [name, ''])), null, 2);
}

export function samePaymentChannel(saved: { code?: string; id?: number }, code: string, existingId?: number) {
  return Boolean(saved?.id && saved.code === code && (existingId === undefined || existingId === saved.id));
}
