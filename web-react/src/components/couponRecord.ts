interface CouponRecord {
  log_id: number;
  redemption_id: number;
  status: string;
  source: string;
  code_type: string;
  voidable?: boolean;
}

export function couponAction(record: CouponRecord) {
  // A missing or zero log_id means the entire code to the legacy endpoint.
  const { redemption_id: code, log_id: log, status, source, code_type } = record;
  if (![code, log].every(id => Number.isSafeInteger(id) && id > 0)) return;
  const body = { log_id: log };
  if (source === 'balance' && code_type === 'balance' && status === 'credited') {
    return { kind: 'debit', path: '/redemptions/' + code + '/refund-balance', body } as const;
  }
  if (source === 'redeem' && code_type === 'model_voucher' && status === 'active' && record.voidable) {
    return { kind: 'void', path: '/redemptions/' + code + '/revoke-voucher', body } as const;
  }
}
