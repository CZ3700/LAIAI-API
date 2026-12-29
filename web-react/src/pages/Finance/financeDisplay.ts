const channelFormat = new Intl.NumberFormat('en-US', {
  minimumFractionDigits: 2, maximumFractionDigits: 8, useGrouping: false,
});
const ledgerFormat = new Intl.NumberFormat('en-US', {
  minimumFractionDigits: 6, maximumFractionDigits: 8, useGrouping: false,
});

/** topup_orders.pay_amount is set when the order is created, before any payment. */
export function formatChannelAmount(order: { pay_amount?: number | null; pay_currency?: string | null }) {
  const code = order.pay_currency?.trim().toUpperCase();
  const amount = order.pay_amount;
  if (!code || amount == null || !Number.isFinite(amount)) return '—';
  const formatted = channelFormat.format(amount);
  return `${code} ${formatted}`;
}

export function formatLedgerUsd(amount: number) {
  return Number.isFinite(amount) ? `USD ${ledgerFormat.format(amount)}` : '—';
}

// Go's third_party_paid filter means pending + a nonempty trade number.
export function orderStatusOptions(t: (key: string) => string) {
  return [
    { label: t('orders.status_unpaid'), value: 'pending' },
    { label: t('ui_shared.order_pending_trade'), value: 'third_party_paid' },
    { label: t('invoices_page.paid_badge'), value: 'paid' },
    { label: t('orders.status_closed'), value: 'closed' },
  ];
}

export function ledgerFilterTypes(types: string[]) {
  // Both names map to the same debit filter in v1FinanceRecharges.
  return types.filter((key) => key !== 'admin_override' || !types.includes('admin_deduct'));
}

export function isFinanceReport(report: { data?: unknown; total?: number; total_amount?: number } | null) {
  return Array.isArray(report?.data) && Number.isSafeInteger(report?.total) &&
    (report?.total ?? -1) >= 0 && Number.isFinite(report?.total_amount);
}
