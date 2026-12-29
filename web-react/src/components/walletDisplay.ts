type Amount = number | string | null | undefined;
const formatters = new Map<string, Intl.NumberFormat>();

// The ledger is always USD, independent of the public model price currency.
// Keep sub-cent amounts visible, including numeric(20,8) debits.
export function walletAmount(value: Amount, locale: string, signed = false) {
  if (value == null || value === '' || !Number.isFinite(Number(value))) return '—';
  const key = locale + (signed ? ':signed' : '');
  let formatter = formatters.get(key);
  if (!formatter) {
    formatter = new Intl.NumberFormat(locale, {
      style: 'currency', currency: 'USD', currencyDisplay: 'narrowSymbol',
      minimumFractionDigits: 2, maximumFractionDigits: 8,
      signDisplay: signed ? 'exceptZero' : 'auto',
    });
    formatters.set(key, formatter);
  }
  return formatter.format(Number(value));
}

const entryLabels: Record<string, string> = {
  online_recharge: 'wallet.online_recharge',
  admin_add: 'ui_shared.wallet_admin_add',
  admin_deduct: 'ui_shared.wallet_admin_deduct',
  admin_override: 'ui_shared.wallet_override',
  gift: 'finance.recharge_type_gift',
  redemption: 'finance.recharge_type_redemption',
  redemption_refund: 'ui_shared.wallet_code_return',
  ark_video_consume: 'finance.recharge_type_ark_video_consume',
  ark_video_refund: 'finance.recharge_type_ark_video_refund',
};

export function walletEntryLabel(entry: { ref_type?: string; recharge_type: string; amount: number }, commission: boolean) {
  const isTransfer = (entry.ref_type || '').toLowerCase().includes('transfer');
  if (commission) {
    if (entry.amount > 0) return 'ui_shared.wallet_earned';
    return isTransfer ? 'ui_shared.wallet_out' : 'ui_shared.wallet_claw';
  }
  if (entry.ref_type === 'affiliate_transfer') return 'finance.recharge_type_transfer';
  return Object.prototype.hasOwnProperty.call(entryLabels, entry.recharge_type)
    ? entryLabels[entry.recharge_type] : 'finance.recharge_type_other';
}
