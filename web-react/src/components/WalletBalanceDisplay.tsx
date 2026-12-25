import React from 'react';
import { Progress, Tag, Typography } from 'antd';
import { DollarCircleOutlined, RightOutlined } from '@ant-design/icons';
import { useThemeStore } from '../store/theme';
import useSettingsStore from '../store/settings';

const { Text } = Typography;

export type WalletTabKey = 'system' | 'gift' | 'commission';

interface WalletBalanceDisplayProps {
  record: {
    balance?: number | string;
    spend?: number | string;
    month_spend?: number | string;
    gift_received?: number | string;
    commission_balance?: number | string;
    pay_enabled?: number;
  };
  showMonth?: boolean;
  onWalletClick?: (record: any, tab?: WalletTabKey) => void;
  width?: number;
  gap?: number;
}

export const WalletBalanceDisplay: React.FC<WalletBalanceDisplayProps> = ({
  record,
  showMonth = true,
  onWalletClick,
  width = 138,
  gap = 16,
}) => {
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';
  const { settings } = useSettingsStore();
  const currencySymbol = settings?.currency?.currency_symbol || '$';

  const balance = Number(record.balance || 0);
  const spend = Number(record.spend || 0);
  const monthSpend = Number(record.month_spend || 0);
  const giftReceived = Number(record.gift_received || 0);
  const commission = Number(record.commission_balance || 0);

  const displaySpend = showMonth ? monthSpend : spend;
  const spendLabel = showMonth ? '本月消费合计' : '累计消费合计';
  const totalPool = Math.max(balance, 0) + Math.max(spend, 0);
  const percent = totalPool > 0 ? Math.min(100, (Math.max(balance, 0) / totalPool) * 100) : 0;
  const giftBarPercent = giftReceived > 0 ? 100 : 0;
  const mutedColor = isLight ? 'rgba(0,0,0,0.45)' : 'rgba(255,255,255,0.45)';

  return (
    <div
      style={{
        display: 'flex',
        alignItems: 'flex-start',
        flexWrap: 'wrap',
        columnGap: gap,
        rowGap: 6,
      }}
    >
      {/* 账户钱包 */}
      <div
        style={{ width, maxWidth: '100%', flex: '1 1 120px', cursor: onWalletClick ? 'pointer' : 'default' }}
        onClick={() => onWalletClick?.(record, 'system')}
      >
        <div style={{ display: 'flex', alignItems: 'center', flexWrap: 'wrap', gap: '2px 6px', marginBottom: 2 }}>
          <Text style={{ color: mutedColor, fontSize: 11, whiteSpace: 'nowrap' }}>账户钱包</Text>
          {record.pay_enabled === 0 && (
            <Tag color="error" style={{ fontSize: 10, padding: '0 4px', margin: 0, lineHeight: '16px', border: 'none' }}>
              禁付
            </Tag>
          )}
        </div>
        <div style={{ lineHeight: 1.25, marginBottom: 4 }}>
          <div style={{ fontSize: 12, fontWeight: 600, fontFamily: 'ui-monospace, monospace' }}>
            <span style={{ color: mutedColor, fontSize: 11, marginRight: 4, fontFamily: 'inherit', fontWeight: 400 }}>
              余额
            </span>
            {currencySymbol}{balance.toFixed(6)}
          </div>
          <div style={{ fontSize: 11, marginTop: 2, color: mutedColor, fontFamily: 'ui-monospace, monospace' }}>
            <span style={{ marginRight: 4, fontFamily: 'inherit' }}>{spendLabel}</span>
            {currencySymbol}{displaySpend.toFixed(6)}
          </div>
        </div>
        <Progress
          percent={percent}
          showInfo={false}
          size="small"
          strokeColor={percent < 10 ? '#ff4d4f' : percent < 40 ? '#faad14' : '#52c41a'}
          railColor={isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.08)'}
          style={{ margin: 0, lineHeight: 1 }}
        />
      </div>

      {/* 赠额与活动口径 */}
      <div
        style={{ width, maxWidth: '100%', flex: '1 1 120px', cursor: onWalletClick ? 'pointer' : 'default' }}
        onClick={() => onWalletClick?.(record, 'gift')}
      >
        <Text style={{ color: mutedColor, fontSize: 11, display: 'block', marginBottom: 2, whiteSpace: 'nowrap' }}>
          赠额与活动
        </Text>
        <div style={{ lineHeight: 1.25, marginBottom: 4, opacity: giftReceived > 0 ? 1 : 0.65 }}>
          <div style={{ fontSize: 12, fontWeight: 500, fontFamily: 'ui-monospace, monospace' }}>
            <span style={{ color: mutedColor, fontSize: 11, marginRight: 4, fontFamily: 'inherit', fontWeight: 400 }}>
              累计获赠
            </span>
            {currencySymbol}{giftReceived.toFixed(6)}
          </div>
          <div style={{ fontSize: 11, marginTop: 2, color: mutedColor }}>
            含活动/补偿/兑换码
          </div>
        </div>
        <Progress
          percent={giftBarPercent}
          showInfo={false}
          size="small"
          strokeColor={giftReceived > 0 ? (isLight ? '#18181b' : '#fafafa') : '#d4d4d8'}
          railColor={isLight ? 'rgba(0,0,0,0.06)' : 'rgba(255,255,255,0.08)'}
          style={{ margin: 0, lineHeight: 1 }}
        />
      </div>

      {/* 佣金钱包（独立账本，有余额时显示金色胶囊） */}
      {commission > 0 && (
        <div
          style={{
            flexBasis: '100%',
            maxWidth: width * 2 + gap,
            display: 'flex',
            alignItems: 'center',
            justifyContent: 'space-between',
            padding: '3px 8px',
            borderRadius: 6,
            border: `1px solid ${isLight ? 'rgba(217, 119, 6, 0.22)' : 'rgba(250, 173, 20, 0.26)'}`,
            background: isLight
              ? 'linear-gradient(135deg, rgba(254, 243, 199, 0.5) 0%, rgba(253, 230, 138, 0.22) 100%)'
              : 'linear-gradient(135deg, rgba(250, 173, 20, 0.12) 0%, rgba(217, 119, 6, 0.05) 100%)',
            cursor: onWalletClick ? 'pointer' : 'default',
            boxSizing: 'border-box',
          }}
          onClick={(e) => {
            e.stopPropagation();
            onWalletClick?.(record, 'commission');
          }}
        >
          <div style={{ display: 'flex', alignItems: 'center', gap: 5 }}>
            <DollarCircleOutlined style={{ fontSize: 12, color: isLight ? '#d97706' : '#faad14' }} />
            <span style={{ color: isLight ? '#92400e' : '#faad14', fontSize: 11, fontWeight: 500 }}>
              佣金钱包
            </span>
          </div>
          <div style={{ display: 'flex', alignItems: 'center', gap: 4 }}>
            <span
              style={{
                fontSize: 12,
                fontWeight: 600,
                color: isLight ? '#b45309' : '#ffe58f',
                fontFamily: 'ui-monospace, monospace',
              }}
            >
              {currencySymbol}{commission.toFixed(6)}
            </span>
            <RightOutlined style={{ fontSize: 9, color: isLight ? '#d97706' : '#faad14', opacity: 0.6 }} />
          </div>
        </div>
      )}
    </div>
  );
};

export default WalletBalanceDisplay;
