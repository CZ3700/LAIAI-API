import React from 'react';
import { useTranslation } from 'react-i18next';
import { toDisplayLocale } from '../utils/language';
import { walletAmount } from './walletDisplay';
import './walletDetails.css';

export type WalletTabKey = 'system' | 'gift' | 'commission';

interface WalletBalanceDisplayProps {
  record: {
    balance?: number | string;
    spend?: number | string;
    month_spend?: number | string;
    calls?: number;
    gift_received?: number | string;
    commission_balance?: number | string;
    pay_enabled?: number;
  };
  showMonth?: boolean;
  showCalls?: boolean;
  onWalletClick?: (record: any, tab?: WalletTabKey) => void;
  width?: number;
  gap?: number;
}

export const WalletBalanceDisplay: React.FC<WalletBalanceDisplayProps> = ({
  record,
  showMonth = true,
  showCalls = false,
  onWalletClick,
  width = 138,
  gap = 16,
}) => {
  const { t, i18n } = useTranslation();
  const locale = toDisplayLocale(i18n.language);
  const amount = (value?: string | number) => walletAmount(value, locale);
  function item(tab: WalletTabKey, content: React.ReactNode) {
    if (!onWalletClick) return <div className="wallet-amount">{content}</div>;
    return (
      <button type="button" className="wallet-amount" onClick={(event) => {
        event.stopPropagation();
        onWalletClick(record, tab);
      }}>
        {content}
      </button>
    );
  }

  return (
    <div className="wallet-preview" style={{ gap: `4px ${gap}px`, maxWidth: width * 2 + gap }}>
      {item('system', <>
        <span>{t('ui_shared.wallet_balance')}</span>
        <strong data-debt={Number(record.balance) < 0}>{amount(record.balance)}</strong>
        {record.pay_enabled === 0 && <span className="wallet-blocked">{t('ui_shared.wallet_blocked')}</span>}
      </>)}
      {item('gift', <>
        <span>{t('ui_shared.wallet_credited')}</span>
        <strong>{amount(record.gift_received)}</strong>
      </>)}
      <div className="wallet-spend">
        <span>{t(showMonth ? 'wallet.month_consumption_total' : 'ui_shared.wallet_spend')}</span>
        <span>{amount(showMonth ? record.month_spend : record.spend)}</span>
      </div>
      {showCalls && <div className="wallet-spend">
        <span>{t('admin.calls')}</span>
        <strong>{record.calls?.toLocaleString(locale) ?? '—'}</strong>
      </div>}
      {Number(record.commission_balance) !== 0 && record.commission_balance != null && item('commission', <>
        <span>{t('wallet.commission_wallet_label')}</span>
        <strong>{amount(record.commission_balance)}</strong>
      </>)}
    </div>
  );
};

export default WalletBalanceDisplay;
