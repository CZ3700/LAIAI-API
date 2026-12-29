import type React from 'react';
import { Form, Input, Radio, Select } from 'antd';
import { useTranslation } from 'react-i18next';
import RuntimeSettingsForm from './RuntimeSettingsForm';
import { isValidCnyRate, isValidCurrencyIds } from './adminRuntime';
import { validUsd } from './policySettings';

export const RegionFlagSvg: React.FC<{ code?: string; flag?: string; style?: React.CSSProperties }> = ({
  code,
  flag,
  style,
}) => {
  const wrapStyle: React.CSSProperties = {
    width: 16,
    height: 12,
    borderRadius: 2,
    flexShrink: 0,
    display: 'inline-block',
    verticalAlign: 'middle',
    boxShadow: '0 0 0 1px rgba(128, 128, 128, 0.25)',
    ...style,
  };

  const key = code || flag || '';

  switch (key) {
    case 'zh':
    case 'CNY':
    case '🇨🇳':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#DE2910" />
          <polygon fill="#FFDE00" points="5,2.2 5.7,4.3 7.9,4.3 6.1,5.6 6.8,7.7 5,6.4 3.2,7.7 3.9,5.6 2.1,4.3 4.3,4.3" />
          <circle cx="9.6" cy="2.1" r="0.7" fill="#FFDE00" />
          <circle cx="11.1" cy="3.6" r="0.7" fill="#FFDE00" />
          <circle cx="11.1" cy="5.7" r="0.7" fill="#FFDE00" />
          <circle cx="9.6" cy="7.2" r="0.7" fill="#FFDE00" />
        </svg>
      );
    case 'zh-TW':
    case 'zh-HK':
    case 'HKD':
    case '🇭🇰':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#DE2910" />
          <g transform="translate(12,9)" fill="#FFFFFF">
            <ellipse cx="0" cy="-2.8" rx="1.2" ry="2.5" transform="rotate(0)" />
            <ellipse cx="0" cy="-2.8" rx="1.2" ry="2.5" transform="rotate(72)" />
            <ellipse cx="0" cy="-2.8" rx="1.2" ry="2.5" transform="rotate(144)" />
            <ellipse cx="0" cy="-2.8" rx="1.2" ry="2.5" transform="rotate(216)" />
            <ellipse cx="0" cy="-2.8" rx="1.2" ry="2.5" transform="rotate(288)" />
          </g>
        </svg>
      );
    case 'TWD':
    case '🇹🇼':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#FE0000" />
          <rect width="12" height="9" fill="#000095" />
          <polygon
            fill="#FFFFFF"
            points="6,1.3 6.6,2.9 8.1,2.1 7.3,3.6 8.9,4.2 7.3,4.8 8.1,6.3 6.6,5.5 6,7.1 5.4,5.5 3.9,6.3 4.7,4.8 3.1,4.2 4.7,3.6 3.9,2.1 5.4,2.9"
          />
          <circle cx="6" cy="4.2" r="1.9" fill="#000095" />
          <circle cx="6" cy="4.2" r="1.5" fill="#FFFFFF" />
        </svg>
      );
    case 'en':
    case 'USD':
    case '🇺🇸':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#FFFFFF" />
          <path d="M0,0H24V2.5H0ZM0,5H24V7.5H0ZM0,10H24V12.5H0ZM0,15H24V18H0Z" fill="#B22234" />
          <rect width="11" height="10" fill="#3C3B6E" />
          <g fill="#FFFFFF">
            <circle cx="2.5" cy="2.5" r="0.7" />
            <circle cx="5.5" cy="2.5" r="0.7" />
            <circle cx="8.5" cy="2.5" r="0.7" />
            <circle cx="4" cy="5" r="0.7" />
            <circle cx="7" cy="5" r="0.7" />
            <circle cx="2.5" cy="7.5" r="0.7" />
            <circle cx="5.5" cy="7.5" r="0.7" />
            <circle cx="8.5" cy="7.5" r="0.7" />
          </g>
        </svg>
      );
    case 'GBP':
    case '🇬🇧':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#012169" />
          <path d="M0,0 L24,18 M24,0 L0,18" stroke="#FFFFFF" strokeWidth="3.2" />
          <path d="M0,0 L24,18 M24,0 L0,18" stroke="#C8102E" strokeWidth="1.6" />
          <path d="M12,0 V18 M0,9 H24" stroke="#FFFFFF" strokeWidth="5.4" />
          <path d="M12,0 V18 M0,9 H24" stroke="#C8102E" strokeWidth="3.2" />
        </svg>
      );
    case 'EUR':
    case '🇪🇺':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#003399" />
          <g fill="#FFCC00" transform="translate(12,9)">
            <circle cx="0" cy="-5.2" r="0.75" />
            <circle cx="2.6" cy="-4.5" r="0.75" />
            <circle cx="4.5" cy="-2.6" r="0.75" />
            <circle cx="5.2" cy="0" r="0.75" />
            <circle cx="4.5" cy="2.6" r="0.75" />
            <circle cx="2.6" cy="4.5" r="0.75" />
            <circle cx="0" cy="5.2" r="0.75" />
            <circle cx="-2.6" cy="4.5" r="0.75" />
            <circle cx="-4.5" cy="2.6" r="0.75" />
            <circle cx="-5.2" cy="0" r="0.75" />
            <circle cx="-4.5" cy="-2.6" r="0.75" />
            <circle cx="-2.6" cy="-4.5" r="0.75" />
          </g>
        </svg>
      );
    case 'ja':
    case 'JPY':
    case '🇯🇵':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#FFFFFF" />
          <circle cx="12" cy="9" r="5" fill="#BC002D" />
        </svg>
      );
    case 'ko':
    case 'KRW':
    case '🇰🇷':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#FFFFFF" />
          <path d="M12,4.5 A4.5,4.5 0 0,1 16.5,9 A4.5,4.5 0 0,1 7.5,9 A4.5,4.5 0 0,1 12,4.5 Z" fill="#CD2E3A" />
          <path d="M7.5,9 A4.5,4.5 0 0,0 16.5,9 A2.25,2.25 0 0,1 12,9 A2.25,2.25 0 0,0 7.5,9 Z" fill="#0047A0" />
          <g stroke="#000000" strokeWidth="1.1" strokeLinecap="round">
            <line x1="4.5" y1="5.5" x2="6.5" y2="3.5" />
            <line x1="17.5" y1="3.5" x2="19.5" y2="5.5" />
            <line x1="4.5" y1="12.5" x2="6.5" y2="14.5" />
            <line x1="17.5" y1="14.5" x2="19.5" y2="12.5" />
          </g>
        </svg>
      );
    case 'SGD':
    case '🇸🇬':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="9" fill="#EF3340" />
          <rect y="9" width="24" height="9" fill="#FFFFFF" />
          <circle cx="5.2" cy="4.5" r="2.7" fill="#FFFFFF" />
          <circle cx="6.2" cy="4.5" r="2.3" fill="#EF3340" />
          <g fill="#FFFFFF">
            <circle cx="6.8" cy="3.1" r="0.45" />
            <circle cx="8.1" cy="4.1" r="0.45" />
            <circle cx="7.6" cy="5.6" r="0.45" />
            <circle cx="6.0" cy="5.6" r="0.45" />
            <circle cx="5.5" cy="4.1" r="0.45" />
          </g>
        </svg>
      );
    case 'AUD':
    case '🇦🇺':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#00008B" />
          <path d="M0,0 L12,9 M12,0 L0,9" stroke="#FFFFFF" strokeWidth="1.8" />
          <path d="M6,0 V9 M0,4.5 H12" stroke="#FFFFFF" strokeWidth="2.8" />
          <path d="M6,0 V9 M0,4.5 H12" stroke="#C8102E" strokeWidth="1.6" />
          <circle cx="6" cy="13.8" r="1.5" fill="#FFFFFF" />
          <circle cx="18" cy="4" r="0.8" fill="#FFFFFF" />
          <circle cx="20.5" cy="7.5" r="0.8" fill="#FFFFFF" />
          <circle cx="15.5" cy="8.2" r="0.8" fill="#FFFFFF" />
          <circle cx="18" cy="13.5" r="0.9" fill="#FFFFFF" />
        </svg>
      );
    case 'CAD':
    case '🇨🇦':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#FF0000" />
          <rect x="6" width="12" height="18" fill="#FFFFFF" />
          <polygon fill="#FF0000" points="12,3.5 13.3,6.8 16,6.3 14.2,9.2 15.5,10.5 12.4,10.5 12.4,14.2 11.6,14.2 11.6,10.5 8.5,10.5 9.8,9.2 8,6.3 10.7,6.8" />
        </svg>
      );
    case 'CHF':
    case '🇨🇭':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#DA291C" />
          <rect x="10.2" y="3.8" width="3.6" height="10.4" fill="#FFFFFF" />
          <rect x="6.8" y="7.2" width="10.4" height="3.6" fill="#FFFFFF" />
        </svg>
      );
    case 'NZD':
    case '🇳🇿':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#00247D" />
          <path d="M0,0 L12,9 M12,0 L0,9" stroke="#FFFFFF" strokeWidth="1.8" />
          <path d="M6,0 V9 M0,4.5 H12" stroke="#FFFFFF" strokeWidth="2.8" />
          <path d="M6,0 V9 M0,4.5 H12" stroke="#CC142B" strokeWidth="1.6" />
          <circle cx="18" cy="4.2" r="0.95" fill="#CC142B" stroke="#FFFFFF" strokeWidth="0.35" />
          <circle cx="20.5" cy="8" r="0.95" fill="#CC142B" stroke="#FFFFFF" strokeWidth="0.35" />
          <circle cx="15.5" cy="8.5" r="0.95" fill="#CC142B" stroke="#FFFFFF" strokeWidth="0.35" />
          <circle cx="18" cy="13.5" r="1.05" fill="#CC142B" stroke="#FFFFFF" strokeWidth="0.35" />
        </svg>
      );
    case 'ms':
    case 'MYR':
    case '🇲🇾':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#FFFFFF" />
          <path d="M0,0H24V2.5H0ZM0,5H24V7.5H0ZM0,10H24V12.5H0ZM0,15H24V18H0Z" fill="#CC0001" />
          <rect width="12" height="10" fill="#010066" />
          <circle cx="5.2" cy="5" r="2.8" fill="#FFCC00" />
          <circle cx="6.1" cy="5" r="2.3" fill="#010066" />
          <circle cx="8.3" cy="5" r="1.4" fill="#FFCC00" />
        </svg>
      );
    case 'th':
    case 'THB':
    case '🇹🇭':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#A51931" />
          <rect y="3" width="24" height="12" fill="#F4F5F8" />
          <rect y="6" width="24" height="6" fill="#2D2A4A" />
        </svg>
      );
    case 'vi':
    case 'VND':
    case '🇻🇳':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#DA251D" />
          <polygon fill="#FFFF00" points="12,3.8 13.3,7.6 17.3,7.6 14.1,9.9 15.3,13.7 12,11.4 8.7,13.7 9.9,9.9 6.7,7.6 10.7,7.6" />
        </svg>
      );
    case 'IDR':
    case '🇮🇩':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="9" fill="#FF0000" />
          <rect y="9" width="24" height="9" fill="#FFFFFF" />
        </svg>
      );
    case 'INR':
    case '🇮🇳':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="6" fill="#FF9933" />
          <rect y="6" width="24" height="6" fill="#FFFFFF" />
          <rect y="12" width="24" height="6" fill="#138808" />
          <circle cx="12" cy="9" r="2.2" fill="none" stroke="#000080" strokeWidth="0.9" />
          <circle cx="12" cy="9" r="0.6" fill="#000080" />
        </svg>
      );
    case 'AED':
    case '🇦🇪':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect x="6" width="18" height="6" fill="#00732F" />
          <rect x="6" y="6" width="18" height="6" fill="#FFFFFF" />
          <rect x="6" y="12" width="18" height="6" fill="#000000" />
          <rect width="6.5" height="18" fill="#FF0000" />
        </svg>
      );
    case 'ar':
    case 'SAR':
    case '🇸🇦':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#006C35" />
          <rect x="6" y="6.5" width="12" height="2" rx="1" fill="#FFFFFF" />
          <rect x="7.5" y="11" width="9" height="1.2" rx="0.6" fill="#FFFFFF" />
        </svg>
      );
    case 'pt':
    case 'BRL':
    case '🇧🇷':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#009C3B" />
          <polygon points="12,2.2 21.5,9 12,15.8 2.5,9" fill="#FFDF00" />
          <circle cx="12" cy="9" r="3.6" fill="#002776" />
          <path d="M8.6,8.2 Q12,6.8 15.4,9.6" stroke="#FFFFFF" strokeWidth="1" fill="none" />
        </svg>
      );
    case 'MXN':
    case '🇲🇽':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="8" height="18" fill="#006847" />
          <rect x="8" width="8" height="18" fill="#FFFFFF" />
          <rect x="16" width="8" height="18" fill="#CE1126" />
          <circle cx="12" cy="9" r="1.8" fill="#8C5A2B" />
        </svg>
      );
    case 'ru':
    case 'RUB':
    case '🇷🇺':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="6" fill="#FFFFFF" />
          <rect y="6" width="24" height="6" fill="#0039A6" />
          <rect y="12" width="24" height="6" fill="#D52B1E" />
        </svg>
      );
    case 'TRY':
    case '🇹🇷':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#E30A17" />
          <circle cx="9.8" cy="9" r="4.2" fill="#FFFFFF" />
          <circle cx="11.1" cy="9" r="3.4" fill="#E30A17" />
          <polygon fill="#FFFFFF" points="14.2,9 16.8,7.9 15.7,10.5 15.7,7.5 16.8,10.1" />
        </svg>
      );
    case 'fr':
    case '🇫🇷':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="8" height="18" fill="#002395" />
          <rect x="8" width="8" height="18" fill="#FFFFFF" />
          <rect x="16" width="8" height="18" fill="#ED2939" />
        </svg>
      );
    case 'de':
    case '🇩🇪':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="6" fill="#000000" />
          <rect y="6" width="24" height="6" fill="#DD0000" />
          <rect y="12" width="24" height="6" fill="#FFCE00" />
        </svg>
      );
    case 'es':
    case '🇪🇸':
      return (
        <svg viewBox="0 0 24 18" style={wrapStyle} aria-hidden="true">
          <rect width="24" height="18" fill="#AA151B" />
          <rect y="4.5" width="24" height="9" fill="#F1BF00" />
          <rect x="5" y="6.8" width="2.8" height="4.4" rx="0.8" fill="#AA151B" />
        </svg>
      );
    default:
      return flag ? <span style={style}>{flag}</span> : null;
  }
};

const fields = [
  'cny_per_usd', 'min_topup_usd', 'currency_display_enabled', 'currency_display_percent',
  'currency_display_user_ids', 'currency_display_org_ids',
];

export default function CurrencySettingsTab() {
  const { t } = useTranslation();
  const idHint = t('ui_admin.currency_ids_hint');
  return (
    <RuntimeSettingsForm fields={fields}>
      {() => (
        <>
          <Form.Item name="cny_per_usd" label={t('ui_admin.currency_rate')}
            extra={t('ui_admin.currency_rate_help')}
            rules={[{ validator: async (_, value) => {
              if (!isValidCnyRate(value ?? '')) {
                throw new Error(t('ui_admin.currency_rate_error'));
              }
            } }]}>
            <Input inputMode="decimal" placeholder="7.3" />
          </Form.Item>
          <Form.Item name="min_topup_usd" label={t('ui_admin.currency_minimum')}
            extra={t('ui_admin.currency_minimum_help')}
            rules={[{ validator: async (_, value) => {
              if (value?.trim() && !validUsd(value)) {
                throw new Error(t('ui_admin.policy_usd_error'));
              }
            } }]}>
            <Input inputMode="decimal" />
          </Form.Item>
          <Form.Item name="currency_display_enabled" label={t('ui_admin.currency_display')}
            extra={t('ui_admin.currency_ledger')}>
            <Radio.Group options={[{ value: 'true', label: t('common.enabled') }, { value: 'false', label: t('common.disabled') }]} />
          </Form.Item>
          <Form.Item name="currency_display_percent" label={t('ui_admin.currency_percent')}
            extra={t('ui_admin.currency_access')}>
            <Select options={['0', '5', '25', '100'].map((value) => ({ value, label: value + '%' }))} />
          </Form.Item>
          {['user', 'org'].map((kind, i) => (
            <Form.Item key={kind} name={'currency_display_' + kind + '_ids'}
              label={i === 0 ? t('ui_admin.currency_users') : t('ui_admin.currency_organizations')}
              rules={[{ validator: async (_, value) => {
                if (!isValidCurrencyIds(value ?? '')) throw new Error(idHint);
              } }]}>
              <Input maxLength={4096} placeholder={idHint} />
            </Form.Item>
          ))}
        </>
      )}
    </RuntimeSettingsForm>
  );
}
