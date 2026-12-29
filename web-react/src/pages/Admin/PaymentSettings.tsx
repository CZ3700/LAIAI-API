import { useEffect, useState, type ReactNode } from 'react';
import { Alert, Button, Card, Descriptions } from 'antd';
import AdminSectionTabs from './AdminSectionTabs';
import { useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { useAuthStore } from '../../store/auth';
import { coreApi } from '../../utils/request';
import { isSuperAdminUser } from '../../utils/roles';
import CurrencySettingsTab from './CurrencySettingsTab';

interface PaymentRoute {
  method: string;
  channel_code: string;
  channel_name: string;
  currency: string;
}

function PaymentRoutes() {
  const { t } = useTranslation();
  const [routes, setRoutes] = useState<PaymentRoute[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [version, setVersion] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    coreApi.get<unknown, { routes: PaymentRoute[] }>('/admin/payment-channels/route-preview', { signal })
      .then((res) => {
        if (!signal.aborted) setRoutes(Array.isArray(res?.routes) ? res.routes : null);
      })
      .catch(() => { if (!signal.aborted) setRoutes(null); })
      .finally(() => { if (!signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [version]);

  return (
    <Card className="admin-localized admin-ops" title={t('ui_admin.runtime_routes')}
      extra={<Button loading={loading} onClick={() => setVersion((v) => v + 1)}>{t('common.refresh')}</Button>}>
      {routes ? (
        <Descriptions bordered column={1} size="small" items={routes.map((r) => ({
          key: r.method,
          label: r.method,
          children: r.channel_code
            ? [r.channel_name, r.channel_code, r.currency].filter(Boolean).join(' · ')
            : t('ui_admin.runtime_unmatched'),
        }))} />
      ) : !loading && <Alert type="warning" title={t('ui_admin.runtime_routes_error')} />}
    </Card>
  );
}

export default function PaymentSettings({ children }: { children: ReactNode }) {
  const { t } = useTranslation();
  const canEdit = useAuthStore((s) => isSuperAdminUser(s.user));
  const [params, setParams] = useSearchParams();
  const current = params.get('tab');
  if (!canEdit) return <Alert type="info" title={t('ui_admin.runtime_payments_restricted')} />;
  return (
    <AdminSectionTabs label={t('admin.payment_channels')} destroyOnHidden activeKey={current === 'currency' || current === 'routes' ? current : 'channels'}
      onChange={(tab) => setParams({ tab }, { replace: true })}
      items={[
        { key: 'channels', label: t('admin.payment_channels'), children },
        { key: 'routes', label: t('ui_admin.runtime_routes_preview'), children: <PaymentRoutes /> },
        { key: 'currency', label: t('ui_admin.runtime_exchange'), children: <CurrencySettingsTab /> },
      ]}
    />
  );
}
