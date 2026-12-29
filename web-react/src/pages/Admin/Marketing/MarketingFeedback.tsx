import { message } from 'antd';
import { isAxiosError } from 'axios';
import i18n, { type TFunction } from 'i18next';
import { useTranslation } from 'react-i18next';
import { apiErrMsg } from '../../../utils/apiErr';

// Ant Design keeps the last validation result. A live label updates existing
// errors when the locale changes without validating or clearing the form.
export function FieldError({ token = 'required' }: { token?: string }) {
  const { t } = useTranslation();
  return <>{t(`ui_marketing.${token}`)}</>;
}

export function marketingError(error: unknown, t: TFunction, fallback: string): string {
  let raw: unknown;
  if (isAxiosError(error)) {
    if (!error.response) return t('common.network_error');
    if (error.response.status === 429) return t('common.rate_limit_wait');
    raw = error.response.data?.error;
  }
  // v1compat.fail returns { error: string }. Older APIs nest error.message.
  const detail = typeof raw === 'string' ? raw : apiErrMsg(error, '');
  switch (detail) {
    case 'title and content are required': return t('ui_marketing.notice_invalid');
    case 'announcement not found': return t('ui_marketing.notice_missing');
    case 'count cannot exceed 500': return t('ui_marketing.count_range');
    case 'quota must be greater than 0': return t('ui_marketing.positive_value');
    case 'expires_at must be in the future': return t('ui_marketing.future_expiry');
    case 'starts_at must be before expires_at': return t('ui_marketing.date_order');
    case 'remark too long (max 500 chars)': return t('ui_marketing.note_too_long');
    case 'redemption code not found': return t('ui_marketing.code_missing');
    case 'generate redemption codes failed':
    case 'allocate redemption activity id failed': return t('ui_marketing.generate_failed');
    case 'revoke voucher failed': return t('ui_marketing.void_failed');
    default: return detail.startsWith('refund redemption failed:') ? t('ui_marketing.reverse_failed') : fallback;
  }
}

// Suppress the generic error toast only. The shared client still handles 401.
export const inlineErrors = { handleErrorInline: true };
export function reportMarketingError(error: unknown, fallback = 'common.request_failed') {
  if (isAxiosError(error) && error.response?.status === 401) return;
  message.error(marketingError(error, i18n.t.bind(i18n), i18n.t(fallback)));
}
