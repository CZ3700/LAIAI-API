import { message } from 'antd';
import { isAxiosError } from 'axios';
import dayjs from 'dayjs';
import i18n from 'i18next';
import request from '../../utils/request';
import { LOG_EXPORT_LIMIT } from './logRuntime';
import { toDisplayLocale } from '../../utils/language';

export const inlineLogErrors = { handleErrorInline: true };

export function exportCounts(total: number) {
  const locale = toDisplayLocale(i18n.language);
  return { limit: LOG_EXPORT_LIMIT.toLocaleString(locale), total: total.toLocaleString(locale) };
}

export function reportLogError(error: unknown, fallback = 'common.fetch_failed') {
  let key = fallback;
  if (isAxiosError(error)) {
    const { response } = error;
    if (response?.status === 401) return; // Handled by the shared request client.
    if (!response) key = 'common.network_error';
    else if (response.status === 429) key = 'common.rate_limit_wait';
    else {
      switch (response.data?.error) {
        case 'task not found': key = 'ui_logs.task_missing'; break;
        case 'task service unavailable': key = 'ui_logs.task_unavailable'; break;
        case 'task cannot be cancelled in current state': key = 'ui_logs.cancel_unavailable'; break;
      }
    }
  }
  message.error(i18n.t(key));
}

export async function downloadLogExport(kind: 'logs' | 'task_logs', params: Record<string, unknown>) {
  const data = await request.get<unknown, Blob>('/' + kind + '/export', {
    ...inlineLogErrors,
    params,
    responseType: 'blob',
  });
  if (!(data instanceof Blob) || data.type.includes('json')) {
    throw new Error('Expected a CSV response');
  }
  const url = URL.createObjectURL(data);
  try {
    const link = document.createElement('a');
    link.href = url;
    link.download = (kind === 'logs' ? 'usage_logs_' : 'task_logs_') + dayjs().format('YYYYMMDDHHmmss') + '.csv';
    link.click();
  } finally {
    URL.revokeObjectURL(url);
  }
}
