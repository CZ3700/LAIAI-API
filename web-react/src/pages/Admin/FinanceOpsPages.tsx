import React, { useEffect, useRef, useState } from 'react';
import {
  Alert, Button, Card, Col, Descriptions, Form, Grid, Input, InputNumber, Modal, Popconfirm, Row, Segmented, Select, Space, Switch, Table, Tag, Typography, message,
} from 'antd';
import {
  AuditOutlined, CreditCardOutlined, DeleteOutlined, FundOutlined, NotificationOutlined, PlusOutlined, SaveOutlined, SettingOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { useAdminFormLanguage } from './useAdminFormLanguage';
import './adminForms.css';
import request, { coreApi } from '../../utils/request';
import PaymentSettings from './PaymentSettings';
import {
  channelProtocols, isChannelConfigValid, parseChannelConfig, paymentConfigExample, samePaymentChannel,
} from './adminRuntime';
import { QueryGuard } from '../../utils/queryGuard';
import { formatApiDateTime } from '../../utils/timedisplay';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';

function flatten(obj: any, prefix = ''): [string, string][] {
  const out: [string, string][] = [];
  if (obj == null || typeof obj !== 'object') return out;
  for (const [k, v] of Object.entries(obj)) {
    const key = prefix ? `${prefix}.${k}` : k;
    if (v && typeof v === 'object' && !Array.isArray(v)) out.push(...flatten(v, key));
    else out.push([key, Array.isArray(v) ? `[${v.length} items]` : String(v)]);
  }
  return out;
}

export const RechargesAdminPage: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const [days, setDays] = useState(14);
  const [data, setData] = useState<any>(null);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    setLoading(true);
    coreApi.get('/admin/analytics', { params: { days } })
      .then((r: any) => setData(r))
      .finally(() => setLoading(false));
  }, [days]);

  return (
    <Card className="admin-localized admin-ops" loading={loading} title={<Space><FundOutlined />{t('admin.recharges', '财务分析')}</Space>}
      extra={<Segmented value={days} onChange={(v) => setDays(Number(v))} options={[{ label: '7D', value: 7 }, { label: '14D', value: 14 }, { label: '30D', value: 30 }]} />}>
      <Descriptions bordered size="small" column={isMobile ? 1 : 2}>
        {flatten(data).map(([k, v]) => (<Descriptions.Item key={k} label={k}>{v}</Descriptions.Item>))}
      </Descriptions>
    </Card>
  );
};

interface PaymentChannel {
  id: number;
  code: string;
  display_name: string;
  protocol: string;
  priority: number;
  pay_methods: string;
  currency: string;
  enabled: number;
  last_test_at: number;
  last_test_ok: number;
  last_test_msg: string;
}

type ChannelDraft = Pick<PaymentChannel, 'code' | 'display_name' | 'protocol' | 'priority' | 'pay_methods' | 'currency'> & {
  enabled: boolean;
  config_json?: string;
};

export const PaymentChannelsPage: React.FC = () => (
  <PaymentSettings><PaymentChannelList /></PaymentSettings>
);

function PaymentChannelList() {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const [rows, setRows] = useState<PaymentChannel[]>([]);
  const [editing, setEditing] = useState<PaymentChannel | null>(null);
  const [open, setOpen] = useState(false);
  const [loading, setLoading] = useState(true);
  const [failed, setFailed] = useState(false);
  const [saving, setSaving] = useState(false);
  const [checking, setChecking] = useState<number | null>(null);
  const [form] = Form.useForm<ChannelDraft>();
  useAdminFormLanguage(form, open);
  const protocol = Form.useWatch('protocol', form);
  const code = Form.useWatch('code', form);
  const orderCurrency = protocol === 'epay' ? 'CNY' : 'USD';
  const query = useRef(new QueryGuard());
  const checkLabel = t('ui_admin.finance_validate');
  const checkError = (reason: string | undefined, fallback: string) => {
    if (reason === 'config decrypt failed') return t('ui_admin.finance_decrypt');
    if (reason === 'missing required config fields') return t('ui_admin.finance_missing');
    return reason || fallback;
  };

  const load = async () => {
    const signal = query.current.begin();
    setLoading(true);
    try {
      const res = await coreApi.get<unknown, { channels: PaymentChannel[] }>('/admin/payment-channels', { signal });
      if (signal.aborted) return;
      if (!Array.isArray(res?.channels)) throw new Error('Missing channels');
      setRows(res.channels);
      setFailed(false);
    } catch {
      if (!signal.aborted) setFailed(true);
    } finally {
      if (!signal.aborted) setLoading(false);
    }
  };
  useEffect(() => {
    void load();
    return () => query.current.dispose();
  }, []);

  const edit = (row: PaymentChannel | null) => {
    setEditing(row);
    form.resetFields();
    form.setFieldsValue(row
      ? { ...row, enabled: row.enabled === 1, config_json: '' }
      : { enabled: false, priority: 0, protocol: 'epay', currency: 'CNY' });
    setOpen(true);
  };

  const onSave = async (v: ChannelDraft) => {
    if (saving) return;
    let config: Record<string, string> | undefined;
    try {
      config = parseChannelConfig(v.config_json);
    } catch {
      form.setFields([{ name: 'config_json', errors: [t('admin.config_json_invalid')] }]);
      return;
    }
    setSaving(true);
    try {
      const saved = await coreApi.post<unknown, { code: string; id: number }>('/admin/payment-channels', {
        code: v.code.trim(), display_name: v.display_name, protocol: v.protocol, priority: v.priority ?? 0,
        pay_methods: v.pay_methods?.trim() || '', currency: v.currency?.trim().toUpperCase() || orderCurrency,
        enabled: Boolean(v.enabled), ...(config ? { config } : {}),
      });
      if (!samePaymentChannel(saved, v.code.trim(), editing?.id)) {
        message.error(t('ui_admin.settings_unconfirmed'));
        return;
      }
      message.success(config ? t('ui_admin.finance_saved') : t('common.saved'));
      form.resetFields();
      setOpen(false);
      await load();
    } catch {
      // Leave edits intact on a server error.
    } finally {
      setSaving(false);
    }
  };

  const checkConfig = async (id: number) => {
    setChecking(id);
    try {
      const res = await coreApi.post<unknown, { ok: boolean; message?: string }>('/admin/payment-channels/' + id + '/test');
      if (isChannelConfigValid(res)) {
        message.success(t('ui_admin.finance_validated'));
      } else {
        message.error(checkError(res?.message, t('ui_admin.finance_invalid')));
      }
      await load();
    } catch {
      // HTTP failures are displayed by the shared interceptor.
    } finally {
      setChecking(null);
    }
  };

  const renderCheck = (row: PaymentChannel) => {
    if (!row.last_test_at) return <Typography.Text type="secondary">{t('ui_admin.finance_unchecked')}</Typography.Text>;
    return (
      <Space vertical size={2}>
        <Tag color={row.last_test_ok ? 'default' : 'error'}>
          {row.last_test_ok ? t('ui_admin.finance_passed') : checkError(row.last_test_msg, t('ui_admin.finance_failed'))}
        </Tag>
        <Typography.Text type="secondary" style={{ fontSize: 12 }}>
          {formatApiDateTime(new Date(row.last_test_at * 1000).toISOString())}
        </Typography.Text>
      </Space>
    );
  };

  const actions = (row: PaymentChannel) => (
    <Space size={4} wrap>
      <Button size="small" loading={checking === row.id} disabled={checking !== null || failed || loading}
        onClick={() => void checkConfig(row.id)}>{checkLabel}</Button>
      <Button size="small" disabled={failed || loading || checking !== null} onClick={() => edit(row)}>{t('common.edit')}</Button>
      <Popconfirm title={t('common.confirm_delete')} onConfirm={async () => {
        try {
          const result = await coreApi.delete<unknown, { deleted: number }>('/admin/payment-channels/' + row.id);
          if (result?.deleted === row.id) message.success(t('ui_admin.finance_deleted'));
          else message.error(t('ui_admin.finance_delete_unknown'));
          await load();
        } catch {
          // The request interceptor displays the failure.
        }
      }}>
        <Button aria-label={t('common.delete')} size="small" danger disabled={failed || loading || checking !== null} icon={<DeleteOutlined />} />
      </Popconfirm>
    </Space>
  );

  return (
    <Card className="admin-localized admin-ops" title={<Space><CreditCardOutlined />{t('admin.payment_channels')}</Space>}
      extra={<Button type="primary" disabled={loading || failed} icon={<PlusOutlined />} onClick={() => edit(null)}>{t('common.add')}</Button>}>
      <Alert type="info" showIcon style={{ marginBottom: 12 }}
        title={t('ui_admin.finance_help')} />
      {failed && <Alert type="error" showIcon title={t('ui_admin.finance_unavailable')}
        action={<Button onClick={load}>{t('common.refresh')}</Button>} />}
      {screens.xs ? (
        <MobileCardList loading={loading} rowKey="id" dataSource={rows} pagination={false}
          renderCard={(r: PaymentChannel) => (
            <MobileCard title={r.display_name || r.code} extra={<Tag>{r.enabled ? t('common.enabled') : t('common.disabled')}</Tag>}>
              <CardRow label={t('ui_admin.finance_code')}><Typography.Text code>{r.code}</Typography.Text></CardRow>
              <CardRow label={t('admin.protocol')}><Tag>{r.protocol}</Tag></CardRow>
              <CardRow label={t('admin.priority')}>{r.priority}</CardRow>
              <CardRow label={t('admin.currency')}>{r.currency || '—'}</CardRow>
              <CardRow label={t('wallet.method')}>{r.pay_methods || t('common.all')}</CardRow>
              <CardRow label={checkLabel}>{renderCheck(r)}</CardRow>
              <CardActions>{actions(r)}</CardActions>
            </MobileCard>
          )} />
      ) : (
        <Table<PaymentChannel> loading={loading} rowKey="id" dataSource={rows} pagination={false} scroll={{ x: 'max-content' }}
          columns={[
            { title: t('ui_admin.finance_code'), dataIndex: 'code' },
            { title: t('common.name'), dataIndex: 'display_name' },
            { title: t('admin.protocol'), dataIndex: 'protocol', render: (v: string) => <Tag>{v}</Tag> },
            { title: t('admin.priority'), dataIndex: 'priority' },
            { title: t('admin.currency'), dataIndex: 'currency' },
            { title: t('wallet.method'), dataIndex: 'pay_methods', render: (v: string) => v || t('common.all') },
            { title: t('common.status'), dataIndex: 'enabled', render: (v: number) => <Tag>{v ? t('common.enabled') : t('common.disabled')}</Tag> },
            { title: checkLabel, render: (_, r) => renderCheck(r) },
            { title: t('common.actions'), render: (_, r) => actions(r) },
          ]} />
      )}
      <Modal className="admin-dialog" title={t('admin.payment_channels')} open={open} forceRender confirmLoading={saving}
        onCancel={() => { if (!saving) { form.resetFields(); setOpen(false); } }} onOk={() => form.submit()}>
        <Form form={form} layout="vertical" disabled={saving} onFinish={onSave}>
          <Form.Item name="code" label={t('admin.payment_code_label')} rules={[
            { required: true, whitespace: true },
            { validator: async (_, value) => {
              if (!editing && rows.some((r) => r.code === value?.trim())) {
                throw new Error(t('ui_admin.finance_duplicate'));
              }
            } },
          ]}><Input disabled={!!editing || saving} /></Form.Item>
          <Form.Item name="display_name" label={t('auth.display_name')}><Input /></Form.Item>
          <Form.Item name="protocol" label={t('admin.protocol')} rules={[{ required: true }]}>
            <Select disabled={!!editing || saving} options={channelProtocols.map((p) => ({ value: p, label: p }))}
              onChange={(value) => form.setFieldValue('currency', value === 'epay' ? 'CNY' : 'USD')} />
          </Form.Item>
          <Row gutter={12}>
            <Col xs={12} sm={6}><Form.Item name="priority" label={t('admin.priority')}><InputNumber precision={0} style={{ width: '100%' }} /></Form.Item></Col>
            <Col xs={12} sm={6}><Form.Item name="currency" label={t('admin.currency')}><Input placeholder={orderCurrency} /></Form.Item></Col>
            <Col xs={12} sm={6}><Form.Item name="pay_methods" label={t('wallet.method')}><Input placeholder="alipay,wechat" /></Form.Item></Col>
            <Col xs={12} sm={6}><Form.Item name="enabled" label={t('common.enabled')} valuePropName="checked"><Switch /></Form.Item></Col>
          </Row>
          <Typography.Paragraph type="secondary">
            {t('ui_admin.finance_currency_hint', { v0: orderCurrency })}
          </Typography.Paragraph>
          {code?.trim() && (
            <Form.Item label={t('ui_admin.finance_callback')}>
              <Typography.Text copyable style={{ overflowWrap: 'anywhere' }}>
                {'https://' + window.location.host + '/api/payment/callback/' + code.trim()}
              </Typography.Text>
            </Form.Item>
          )}
          <Form.Item name="config_json" label={editing ? t('admin.config_json_label') : t('ui_admin.finance_config')}
            extra={t('ui_admin.finance_config_help')}
            validateTrigger="onBlur"
            rules={[
              { required: !editing, whitespace: true },
              { validator: async (_, value) => {
                try { parseChannelConfig(value); }
                catch { throw new Error(t('admin.config_json_invalid')); }
              } },
            ]}>
            <Input.TextArea rows={6} autoComplete="off" spellCheck={false} placeholder={paymentConfigExample(protocol)} />
          </Form.Item>
        </Form>
      </Modal>
    </Card>
  );
}

export const AnnouncementsAdminPage: React.FC = () => {
  const { t } = useTranslation();
  const [rows, setRows] = useState<any[]>([]);
  const [open, setOpen] = useState(false);
  const [editing, setEditing] = useState<any | null>(null);
  const [form] = Form.useForm();
  useAdminFormLanguage(form, open);

  const load = async () => {
    const r: any = await request.get('/announcements');
    setRows(Array.isArray(r?.data) ? r.data : []);
  };
  useEffect(() => { void load(); }, []);

  const onSave = async (v: { title: string; content: string; is_pinned: boolean; is_active: boolean; is_popup: boolean }) => {
    const body = { title: v.title.trim(), content: v.content, is_pinned: v.is_pinned ? 1 : 0, is_active: v.is_active ? 1 : 0, is_popup: v.is_popup ? 1 : 0 };
    if (editing) await request.put(`/announcements/${editing.id}`, body);
    else await request.post('/announcements', body);
    setOpen(false);
    await load();
  };

  return (
    <Card className="admin-localized admin-ops" title={<Space><NotificationOutlined />{t('admin.announcements', '系统公告')}</Space>}
      extra={<Button type="primary" icon={<PlusOutlined />} onClick={() => { setEditing(null); form.resetFields(); form.setFieldsValue({ is_active: true }); setOpen(true); }}>{t('common.add', '新建')}</Button>}>
      <Table rowKey="id" dataSource={rows} pagination={false} scroll={{ x: 'max-content' }}
        columns={[
          { title: 'ID', dataIndex: 'id', width: 60 },
          { title: t('ui_admin.finance_title'), dataIndex: 'title' },
          { title: t('common.pinned'), dataIndex: 'is_pinned', width: 70, render: (v: number) => (v ? <Tag color="indigo">{t('common.pinned')}</Tag> : '-') },
          { title: t('common.status'), dataIndex: 'is_active', width: 80, render: (v: number) => <Tag>{v ? t('common.enabled') : t('common.disabled')}</Tag> },
          { title: t('tickets.updated_at'), dataIndex: 'updated_at', width: 170, render: (v: string) => formatApiDateTime(v) },
          { title: t('common.actions', '操作'), width: 130, render: (_: unknown, r: any) => (
            <Space size={4}>
              <Button size="small" onClick={() => { setEditing(r); form.resetFields(); form.setFieldsValue({ ...r, is_pinned: !!r.is_pinned, is_active: !!r.is_active, is_popup: !!r.is_popup }); setOpen(true); }}>{t('common.edit')}</Button>
              <Popconfirm title={t('common.confirm_delete')} onConfirm={async () => { await request.delete(`/announcements/${r.id}`); await load(); }}>
                <Button aria-label={t('common.delete')} size="small" danger icon={<DeleteOutlined />} />
              </Popconfirm>
            </Space>
          ) },
        ]} />
      <Modal className="admin-dialog" title={t('ui_admin.finance_announcement')} open={open} onCancel={() => setOpen(false)} onOk={() => form.submit()}>
        <Form form={form} layout="vertical" onFinish={onSave}>
          <Form.Item name="title" label={t('ui_admin.finance_title')} rules={[{ required: true, whitespace: true }]}><Input /></Form.Item>
          <Form.Item name="content" label={t('ui_admin.finance_content')} rules={[{ required: true, whitespace: true }]}><Input.TextArea rows={5} /></Form.Item>
          <Space wrap size={16}>
            <Form.Item name="is_pinned" label={t('common.pinned')} valuePropName="checked"><Switch /></Form.Item>
            <Form.Item name="is_popup" label={t('ui_admin.finance_popup')} valuePropName="checked"><Switch /></Form.Item>
            <Form.Item name="is_active" label={t('ark_monitor.btn_enable')} valuePropName="checked"><Switch /></Form.Item>
          </Space>
        </Form>
      </Modal>
    </Card>
  );
};

interface AdminLog {
  id: number;
  created_at: number;
  action: string;
  actor: string;
  target: string;
  detail: string;
  ip: string;
}

interface AdminLogPage {
  items: AdminLog[];
  page: number;
  page_size: number;
  total: number;
}

export const AuditLogsPage: React.FC = () => {
  const { t } = useTranslation();
  const isMobile = Boolean(Grid.useBreakpoint().xs);
  const [report, setReport] = useState<AdminLogPage | null>(null);
  const [page, setPage] = useState(1);
  const [action, setAction] = useState('');
  const [version, setVersion] = useState(0);
  const [loading, setLoading] = useState(true);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    coreApi.get<unknown, AdminLogPage>('/admin/audit-logs', {
      params: { page, action: action.trim() || undefined }, signal,
    })
      .then((result) => {
        if (signal.aborted) return;
        if (!Array.isArray(result?.items) || result.page !== page || !(result.page_size > 0) || !(result.total >= 0)) {
          throw new Error('Incomplete audit history');
        }
        const lastPage = Math.max(1, Math.ceil(result.total / result.page_size));
        if (lastPage < page) setPage(lastPage);
        else setReport(result);
      })
      .catch(() => { if (!signal.aborted) setReport(null); })
      .finally(() => { if (!signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [page, action, version]);

  const rows = report?.items || [];
  const pagination = {
    current: page,
    pageSize: report?.page_size,
    total: report?.total || 0,
    showSizeChanger: false,
    onChange: setPage,
  };
  const formatTs = (v: number | string) =>
    typeof v === 'number'
      ? formatApiDateTime(new Date(v * (v < 1e12 ? 1000 : 1)).toISOString())
      : formatApiDateTime(v);

  return (
    <Card className="admin-localized admin-ops" title={<Space><AuditOutlined />{t('admin.audit_logs', '审计日志')}</Space>}>
      <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', marginBottom: 12 }}>
        <Input allowClear style={{ maxWidth: 320, flex: '1 1 160px' }}
          value={action} aria-label={t('ui_admin.finance_action')} placeholder={t('ui_admin.finance_action')}
          onChange={(e) => { setPage(1); setAction(e.target.value); }} />
        <Button loading={loading} onClick={() => setVersion((v) => v + 1)}>{t('common.refresh')}</Button>
      </div>
      {!report && !loading ? (
        <Alert type="error" title={t('ui_admin.finance_logs_unavailable')} />
      ) : isMobile ? (
        <MobileCardList
          pagination={pagination}
          loading={loading}
          rowKey="id"
          dataSource={rows}
          renderCard={(r: AdminLog) => (
            <MobileCard
              title={<Tag style={{ margin: 0 }}>{r.action}</Tag>}
              extra={<Typography.Text type="secondary" style={{ fontSize: 12 }}>{formatTs(r.created_at)}</Typography.Text>}
            >
              <CardRow label={t('admin.audit_actor', '操作者')}>{r.actor || '-'}</CardRow>
              <CardRow label={t('admin.audit_target', '目标')}><span style={{ wordBreak: 'break-all' }}>{r.target || '-'}</span></CardRow>
              <CardRow label={t('common.detail', '详情')}><span style={{ wordBreak: 'break-word' }}>{r.detail || '-'}</span></CardRow>
              <CardRow label="IP">{r.ip || '-'}</CardRow>
            </MobileCard>
          )}
        />
      ) : (
        <Table<AdminLog> pagination={pagination} loading={loading} rowKey="id" dataSource={rows} scroll={{ x: 900 }}
          columns={[
            { title: t('common.time', '时间'), dataIndex: 'created_at', width: 170, render: formatTs },
            { title: t('admin.audit_actor', '操作者'), dataIndex: 'actor', width: 120 },
            { title: t('admin.audit_action', '动作'), dataIndex: 'action', render: (v: string) => <Tag>{v}</Tag> },
            { title: t('admin.audit_target', '目标'), dataIndex: 'target', ellipsis: true },
            { title: t('common.detail', '详情'), dataIndex: 'detail', ellipsis: true },
            { title: 'IP', dataIndex: 'ip', width: 130 },
          ]} />
      )}
    </Card>
  );
};

export const SystemSettingsPage: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const [settings, setSettings] = useState<Record<string, string>>({});
  const [dirty, setDirty] = useState<Record<string, string>>({});
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    coreApi.get('/admin/settings').then((r: any) => setSettings(r?.settings || {})).finally(() => setLoading(false));
  }, []);

  const onSave = async () => {
    if (Object.keys(dirty).length === 0) return;
    setSaving(true);
    try {
      await coreApi.put('/admin/settings', dirty);
      setSettings((s) => ({ ...s, ...dirty }));
      setDirty({});
      message.success(t('common.saved', '设置已保存'));
    } finally {
      setSaving(false);
    }
  };

  const keys = Object.keys(settings).sort();
  return (
    <Card className="admin-localized admin-ops" loading={loading} title={<Space><SettingOutlined />{t('admin.settings', '系统设置')}</Space>}
      extra={<Button type="primary" icon={<SaveOutlined />} loading={saving} disabled={!Object.keys(dirty).length} onClick={onSave}>{t('common.save')} ({Object.keys(dirty).length})</Button>}>
      <Space direction="vertical" style={{ width: '100%' }} size={8}>
        {keys.map((k) => (
          <div
            key={k}
            style={{
              display: 'flex',
              flexDirection: isMobile ? 'column' : 'row',
              gap: isMobile ? 6 : 12,
              alignItems: isMobile ? 'stretch' : 'center',
            }}
          >
            <Typography.Text code style={{ width: isMobile ? '100%' : 280, flexShrink: 0, wordBreak: 'break-all' }}>{k}</Typography.Text>
            <Input aria-label={k} value={dirty[k] ?? settings[k]} onChange={(e) => setDirty((d) => ({ ...d, [k]: e.target.value }))} />
          </div>
        ))}
      </Space>
    </Card>
  );
};
