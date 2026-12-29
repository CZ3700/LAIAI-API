import { readBonusTiers } from './topupBonus.ts';

export interface RechargeRecord {
  id: number | string;
  order_no: string;
  status: number | string;
  provider: string;
  created_at: number | string;
  amount_usd: string | number;
  pay_amount?: string | number;
  pay_currency?: string;
}

export function paymentAmount(row: Pick<RechargeRecord, 'pay_currency' | 'pay_amount'>) {
  if (!row.pay_currency || row.pay_amount == null) return '—';
  return `${row.pay_currency} ${row.pay_amount}`;
}

export interface LedgerRecord {
  id: number | string;
  kind?: string;
  entry_type?: string;
  reason?: string;
  description?: string;
  created_at: number | string;
  delta: string | number;
  balance_after: string | number;
}

export interface LedgerPage {
  rows: LedgerRecord[];
  pagination?: { current: number; pageSize: number; total: number };
}

// /api/ledger is paginated. Earlier servers returned the whole list in entries.
export function readLedgerPage(data: {
  items?: LedgerRecord[]; entries?: LedgerRecord[]; page?: number; page_size?: number; total?: number;
} | LedgerRecord[]): LedgerPage {
  if (Array.isArray(data)) return { rows: data };
  const rows = data.items ?? data.entries;
  if (!Array.isArray(rows)) throw new Error('Invalid ledger response');
  if (!data.page || !data.page_size || data.total == null) return { rows };
  return { rows, pagination: { current: data.page, pageSize: data.page_size, total: data.total } };
}

// TopupOrder.CreatedAt uses Unix seconds. Preserve ISO and millisecond values.
export function walletTime(raw: number | string) {
  if (/^\d{10}$/.test(String(raw))) return Number(raw) * 1000;
  if (/^\d{13}$/.test(String(raw))) return Number(raw);
  return raw;
}

export function orderStatus(raw: RechargeRecord['status']) {
  switch (String(raw)) {
    case '0': return 'pending';
    case '1': return 'paid';
    case '2': return 'failed';
    case '4': return 'expired';
    default: return String(raw ?? '');
  }
}

export interface OrderQuery {
  page: number;
  start_date?: string;
  end_date?: string;
  provider?: string;
  status?: string;
  focus_order?: string;
}

export interface OrderResponse {
  data: RechargeRecord[];
  total?: number;
  page?: number;
  page_size?: number;
  providers?: string[];
  statuses?: RechargeRecord['status'][];
  focused?: RechargeRecord;
}

export function readOrderPage(response: OrderResponse, query: OrderQuery, day: (time: RechargeRecord['created_at']) => string) {
  const { data, page, page_size: size, total } = response;
  if (!Array.isArray(data)) throw new Error('Invalid order list');
  const focused = query.focus_order
    ? [response.focused, ...data].find(order => order?.order_no === query.focus_order)
    : undefined;
  const providers = [...new Set((response.providers ?? data.map(row => row.provider)).filter(Boolean))];
  const statuses = [...new Set((response.statuses ?? data.map(row => row.status)).map(orderStatus).filter(Boolean))];
  const common = { focused, providers, statuses };
  if (page != null || size != null) {
    if (page !== query.page || !size || !Number.isSafeInteger(size) || size < 1 || data.length > size ||
        total == null || !Number.isSafeInteger(total) || total < data.length) {
      throw new Error('Invalid order page');
    }
    return { ...common, rows: data, pagination: { current: page, pageSize: size, total }, limited: false };
  }

  // A pre-pagination server ignores the query string and returns only its last 100 rows.
  const rows = data.filter(row => {
    if (query.provider && row.provider !== query.provider) return false;
    if (query.status && orderStatus(row.status) !== query.status) return false;
    if (!query.start_date && !query.end_date) return true;
    const date = day(row.created_at);
    return (!query.start_date || date >= query.start_date) && (!query.end_date || date <= query.end_date);
  });
  return { ...common, rows, pagination: undefined, limited: data.length >= 100 };
}

export interface PaymentMethod {
  provider: string;
  label?: string;
  currency?: string;
}

export interface PaymentMethods {
  pay_enabled?: boolean;
  methods: PaymentMethod[];
  bonus_tiers?: string;
  amount_options?: number[];
}

export function paymentOptions(data: PaymentMethods) {
  if (data?.pay_enabled === false) return [];
  if (!Array.isArray(data?.methods)) throw new Error('Invalid payment methods');
  return data.methods.filter(method => method?.provider).map(({ provider, label, currency }) => ({
    value: provider,
    label: [label || provider, currency].filter(Boolean).join(' · '),
  }));
}

export function paymentCatalog(data: PaymentMethods) {
  const methods = paymentOptions(data);
  const enabled = data.pay_enabled !== false;
  const amounts = enabled && Array.isArray(data.amount_options)
    ? [...new Set(data.amount_options.filter(n => Number.isFinite(n) && n >= 1 && n <= 10000))]
    : [];
  return { enabled, methods, amounts, tiers: enabled ? readBonusTiers(data.bonus_tiers) : [] };
}

export function topupPayload(values: { amount_usd: number | string; provider: string }) {
  return { provider: values.provider, amount_usd: String(values.amount_usd) };
}

export interface PaymentAction {
  order: string;
  url?: string;
  requirements?: string;
}

export function paymentAction(data: { order_no: string; pay_url?: string; requirements?: string; bonus_usd?: string }): PaymentAction {
  if (!data?.order_no) throw new Error('Missing order number');
  const order = data.order_no;
  const url = data.pay_url?.trim();
  if (url) {
    try {
      if (['https:', 'http:'].includes(new URL(url).protocol)) return { order, url };
    } catch { /* Keep the order reference visible for a malformed checkout link. */ }
  }
  if (data.requirements?.trim()) return { order, requirements: data.requirements };
  return { order };
}

// PayPal and EPay use different names for the merchant order number.
// Return parameters are only a lookup hint. Status comes from the order list.
export function walletReturnPath(search: string, previousOrder = '') {
  const gateway = new URLSearchParams(search);
  const order = gateway.get('order_no') || gateway.get('out_trade_no') || previousOrder;
  const status = gateway.get('status');
  const params = new URLSearchParams();
  if (order && /^[\w.-]{1,128}$/.test(order)) params.set('order_no', order);
  if (status === 'success' || status === 'cancel') params.set('status', status);
  return params.size ? `/wallet?${params}` : '/wallet';
}
