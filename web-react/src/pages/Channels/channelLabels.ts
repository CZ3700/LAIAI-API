import { useEffect, useRef, type KeyboardEvent } from 'react';
import type { FormInstance } from 'antd';
import type { TFunction } from 'i18next';
import { localizeClassificationName } from '../../utils/language.ts';

export function channelProviderLabel(provider: { name?: string; name_en?: string }, language: string, t: TFunction) {
  if (provider.name === '兼容') return t('ui_channels.compatible');
  if (provider.name === '官方') return t('ui_channels.official');
  return localizeClassificationName(provider, language, t);
}

export function matchesProviderName(name: string | undefined, query: string, language: string, t: TFunction) {
  if (!name) return false;
  const needle = query.toLowerCase();
  if (name.toLowerCase().includes(needle)) return true;
  return channelProviderLabel({ name }, language, t).toLowerCase().includes(needle);
}

// A language switch replaces the rules, but Ant Design retains their previous
// error strings. Revalidate only errors that are already visible, never drafts.
export function useLocalizedErrors(form: FormInstance, t: TFunction, active: boolean) {
  const previous = useRef(t);
  useEffect(() => {
    if (previous.current === t) return;
    previous.current = t;
    if (!active) return;
    const invalid = form.getFieldsError().filter(field => field.errors.length > 0);
    if (invalid.length) void form.validateFields(invalid.map(field => field.name)).catch(() => {});
  }, [active, form, t]);
}

// Ant Design tags and table rows are not native buttons. Keep key events
// from nested inputs and actions local to the control that owns the focus.
export function activateWithKeyboard(event: KeyboardEvent<HTMLElement>) {
  if (event.target !== event.currentTarget || event.repeat || event.defaultPrevented) return;
  if (event.key !== 'Enter' && event.key !== ' ') return;
  event.preventDefault();
  event.currentTarget.click();
}

const periods = { 日: 'day', 周: 'week', 月: 'month', 总: 'total' } as const;
type Period = typeof periods[keyof typeof periods];

export function quotaOrder(t: TFunction, lower: Period, upper: Period) {
  return t('ui_channels.quota_order', {
    lower: t('ui_channels.quota_' + lower),
    upper: t('ui_channels.quota_' + upper),
  });
}

// The common quota validator returns domain messages, including a period
// before the minimum error. Leave any new, unrecognized reason unchanged.
export function localizedQuotaError(t: TFunction, reason: string) {
  const match = /^([日周月总])额度不能大于([日周月总])额度$/.exec(reason);
  if (match) return quotaOrder(t, periods[match[1] as keyof typeof periods], periods[match[2] as keyof typeof periods]);
  if (/^[日周月总]额度不能小于 -1$/.test(reason)) return t('ui_channels.invalid_quota');
  return reason;
}
