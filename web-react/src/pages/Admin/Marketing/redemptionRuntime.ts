import dayjs, { type Dayjs } from 'dayjs';

export type UsageLimit = { unlimited: boolean; count: number };

function resolveUsageLimit(value: UsageLimit | undefined): number {
  if (value?.unlimited) return 0; // laiai-v2 backend uses 0 = unlimited
  const count = Math.trunc(Number(value?.count) || 1);
  return count >= 1 ? count : 1;
}

export type RedemptionForm = {
  name: string;
  prefix?: string;
  code_type: 'balance' | 'model_voucher';
  count: number;
  quota: number;
  worth_quota?: number;
  max_uses_limit?: UsageLimit;
  per_user_limit_ctl?: UsageLimit;
  effective_immediately?: boolean;
  permanent?: boolean;
  starts_at?: Dayjs;
  expires_at?: Dayjs;
  eligibility_enabled?: boolean;
  condition_match?: number;
  cond_min_balance_on?: boolean;
  cond_min_balance?: number;
  cond_month_spend_on?: boolean;
  cond_month_spend?: number;
  cond_total_spend_on?: boolean;
  cond_total_spend?: number;
  cond_month_recharge_on?: boolean;
  cond_month_recharge?: number;
  cond_total_recharge_on?: boolean;
  cond_total_recharge?: number;
  remark?: string;
};

export function redemptionPayload(vals: RedemptionForm) {
  const eligOn = Boolean(vals.eligibility_enabled);
  return {
    name: String(vals.name || '').trim(),
    prefix: String(vals.prefix || 'LAIAI').trim(),
    code_type: vals.code_type || 'balance',
    count: Number(vals.count || 1),
    quota: Number(vals.quota || 0),
    worth_quota: vals.code_type === 'model_voucher' ? Number(vals.worth_quota || 0) : 0,
    // Both types credit the full amount. Keep the legacy fields neutral.
    voucher_discount: 1,
    allowed_models: [],
    max_uses: resolveUsageLimit(vals.max_uses_limit),
    per_user_limit: resolveUsageLimit(vals.per_user_limit_ctl),
    valid_days: 0,
    starts_at: !vals.effective_immediately && vals.starts_at ? dayjs(vals.starts_at).toISOString() : '',
    expires_at: !vals.permanent && vals.expires_at ? dayjs(vals.expires_at).toISOString() : '',
    condition_match: Number(vals.condition_match || 0),
    cond_min_balance: eligOn && vals.cond_min_balance_on ? Number(vals.cond_min_balance || 0) : 0,
    cond_month_spend: eligOn && vals.cond_month_spend_on ? Number(vals.cond_month_spend || 0) : 0,
    cond_total_spend: eligOn && vals.cond_total_spend_on ? Number(vals.cond_total_spend || 0) : 0,
    cond_month_recharge: eligOn && vals.cond_month_recharge_on ? Number(vals.cond_month_recharge || 0) : 0,
    cond_total_recharge: eligOn && vals.cond_total_recharge_on ? Number(vals.cond_total_recharge || 0) : 0,
    remark: String(vals.remark || '').trim(),
  };
}

export type ReversalTarget = { log_id: number } | { user_id: number } | 'code';

export function redemptionReversal(
  item: { id: number; code_type: RedemptionForm['code_type'] },
  target: ReversalTarget,
) {
  if (!Number.isSafeInteger(item.id) || item.id <= 0) return null;
  if (item.code_type !== 'model_voucher' && item.code_type !== 'balance') return null;
  const action = item.code_type === 'model_voucher' ? 'revoke-voucher' : 'refund-balance';
  const url = '/redemptions/' + item.id + '/' + action;
  if (target === 'code') return { url, body: {} };

  // The server interprets two zero IDs as a whole-code reversal.
  if (target && 'log_id' in target && Number.isSafeInteger(target.log_id) && target.log_id > 0) {
    return { url, body: { log_id: target.log_id } };
  }
  if (target && 'user_id' in target && Number.isSafeInteger(target.user_id) && target.user_id > 0) {
    return { url, body: { user_id: target.user_id } };
  }
  return null;
}

// Match the coupon history API, which adds whole days in UTC.
export function voucherRecordDeadline(
  validDays: number | undefined,
  redeemed: Date | null,
  codeDeadline: Date | null,
) {
  if (!validDays || validDays <= 0) return codeDeadline;
  if (!redeemed) return null;
  const deadline = new Date(redeemed);
  deadline.setUTCDate(deadline.getUTCDate() + validDays);
  return deadline;
}
