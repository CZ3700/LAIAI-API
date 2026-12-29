import { preferences } from '../../utils/preferences';
import React, { useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Descriptions,
  Form,
  Grid,
  Input,
  Modal,
  Select,
  Space,
  Table,
  Tag,
  Typography,
  message,
} from 'antd';
import { CustomerServiceOutlined, EyeOutlined, MessageOutlined, PlusOutlined, ReloadOutlined } from '@ant-design/icons';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { coreApi } from '../../utils/request';
import useAuthStore from '../../store/auth';
import useSettingsStore from '../../store/settings';
import { consoleFormat } from '../../layouts/consoleFormat';
import { isFullAdminUser, isSupportOnlyUser } from '../../utils/roles';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';

interface TicketItem {
  id: number;
  ticket_no: string;
  org_id: number;
  user_id: number;
  user_email?: string;
  user_display_name?: string;
  org_name?: string;
  category: string;
  subject: string;
  content: string;
  related_log_id?: string;
  status: 'open' | 'replied' | 'closed' | string;
  admin_reply?: string;
  replied_by?: string;
  replied_at?: string | null;
  created_at: string;
  updated_at: string;
}

export const SupportTicketsPage: React.FC<{ mode: 'user' | 'admin' }> = ({ mode }) => {
  const { t, i18n } = useTranslation();
  const format = consoleFormat(i18n.language);
  const statuses: Record<string, { color: string; label: string }> = {
    open: { color: 'orange', label: t('tickets.open') },
    replied: { color: 'blue', label: t('tickets.answered') },
    closed: { color: 'default', label: t('tickets.closed') },
  };
  const categories: Record<string, string> = {
    general: t('tickets.general'),
    billing: t('tickets.billing'),
    api: t('tickets.api'),
    model: t('tickets.model'),
    account: t('tickets.account'),
    other: t('tickets.other'),
  };
  const categoryOptions = Object.entries(categories).map(([value, label]) => ({ value, label }));
  const categoryLabel = (value: string) => categories[value] || value || categories.general;
  const statusTag = (value: string) => (
    <Tag color={statuses[value]?.color || 'default'}>{statuses[value]?.label || value}</Tag>
  );
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const navigate = useNavigate();
  const user = useAuthStore((s) => s.user);
  const { settings } = useSettingsStore();
  const adminPath = settings?.site?.admin_path || preferences.getItem('laiai_admin_path') || 'admin';

  const isAdminMode = mode === 'admin';
  const canReply = isAdminMode && isFullAdminUser(user);
  const isReadOnlySupport = isAdminMode && isSupportOnlyUser(user);

  const [loading, setLoading] = useState(true);
  const [tickets, setTickets] = useState<TicketItem[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [statusFilter, setStatusFilter] = useState<string | undefined>(undefined);
  const [categoryFilter, setCategoryFilter] = useState<string | undefined>(undefined);
  const [keyword, setKeyword] = useState('');

  const [createOpen, setCreateOpen] = useState(false);
  const [createSubmitting, setCreateSubmitting] = useState(false);
  const [createForm] = Form.useForm();

  const [detailTicket, setDetailTicket] = useState<TicketItem | null>(null);
  const [replySubmitting, setReplySubmitting] = useState(false);
  const [replyForm] = Form.useForm();

  const [search, setSearch] = useState('');
  const [revision, setRevision] = useState(0);
  const [loadFailed, setLoadFailed] = useState(false);
  const refresh = () => setRevision(n => n + 1);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setLoading(true);
    setLoadFailed(false);
    const endpoint = isAdminMode ? '/admin/tickets' : '/tickets';
    coreApi.get<unknown, { tickets: TicketItem[]; total: number }>(endpoint, {
      signal,
      params: {
        page, page_size: 20, status: statusFilter,
        category: isAdminMode ? categoryFilter : undefined,
        q: isAdminMode && search ? search : undefined,
      },
    }).then(res => {
      if (signal.aborted) return;
      const lastPage = Math.max(1, Math.ceil(res.total / 20));
      if (page > lastPage) {
        setPage(lastPage);
        return;
      }
      setTickets(res.tickets);
      setTotal(res.total);
    }).catch(() => {
      if (!signal.aborted) setLoadFailed(true);
    }).finally(() => {
      if (!signal.aborted) setLoading(false);
    });
    return () => controller.abort();
  }, [isAdminMode, user?.org_id, page, statusFilter, categoryFilter, search, revision]);

  const onCreateTicket = async () => {
    const vals = await createForm.validateFields().catch(() => null);
    if (!vals) return;
    setCreateSubmitting(true);
    try {
      await coreApi.post('/tickets', {
        category: vals.category || 'general',
        subject: String(vals.subject || '').trim(),
        related_log_id: String(vals.related_log_id || '').trim(),
        content: String(vals.content || '').trim(),
      });
      message.success(t('tickets.created'));
      setCreateOpen(false);
      createForm.resetFields();
      setPage(1);
      setStatusFilter(undefined);
      refresh();
    } catch {
      // The interceptor reports the failure. Keep the draft open.
    } finally {
      setCreateSubmitting(false);
    }
  };

  const openDetail = (item: TicketItem) => {
    setDetailTicket(item);
    replyForm.setFieldsValue({
      admin_reply: item.admin_reply || '',
      status: item.status === 'open' ? 'replied' : item.status,
    });
  };

  const onSubmitReply = async () => {
    if (!detailTicket || !canReply) return;
    const vals = await replyForm.validateFields().catch(() => null);
    if (!vals) return;
    setReplySubmitting(true);
    try {
      const res: any = await coreApi.post(`/admin/tickets/${detailTicket.id}/reply`, {
        admin_reply: String(vals.admin_reply || '').trim(),
        status: vals.status || 'replied',
      });
      message.success(t('tickets.replied'));
      const updated = res?.ticket || detailTicket;
      setDetailTicket({ ...detailTicket, ...updated });
      refresh();
    } catch {
      // Keep the ticket and unsaved reply intact on failure.
    } finally {
      setReplySubmitting(false);
    }
  };

  const onUpdateStatus = async (status: string) => {
    if (!detailTicket || !canReply) return;
    setReplySubmitting(true);
    try {
      const res: any = await coreApi.patch(`/admin/tickets/${detailTicket.id}/status`, { status });
      message.success(t('tickets.status_updated'));
      const updated = res?.ticket || detailTicket;
      setDetailTicket({ ...detailTicket, ...updated });
      refresh();
    } catch {
      // Keep the ticket and unsaved reply intact on failure.
    } finally {
      setReplySubmitting(false);
    }
  };

  const columns: any[] = [
    {
      title: t('tickets.no'),
      dataIndex: 'ticket_no',
      width: 130,
      render: (v: string) => <Typography.Text code>{v}</Typography.Text>,
    },
    ...(isAdminMode
      ? [
          {
            title: t('tickets.submitter_org'),
            key: 'submitter',
            width: 210,
            render: (_: unknown, r: TicketItem) => (
              <div style={{ lineHeight: 1.35 }}>
                <div>{r.user_email || `UID:${r.user_id}`}</div>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {[r.org_name || t('tickets.org_id', { id: r.org_id }), r.user_display_name].filter(Boolean).join(' · ')}
                </Typography.Text>
              </div>
            ),
          },
        ]
      : []),
    {
      title: t('tickets.category'),
      dataIndex: 'category',
      width: 170,
      render: (v: string) => <Tag style={{ whiteSpace: 'normal' }}>{categoryLabel(v)}</Tag>,
    },
    {
      title: t('tickets.subject'),
      dataIndex: 'subject',
      ellipsis: true,
    },
    {
      title: t('tickets.related_log'),
      dataIndex: 'related_log_id',
      width: 170,
      ellipsis: true,
      render: (v: string) =>
        v ? (
          <Typography.Text copyable style={{ fontFamily: 'monospace', fontSize: 12 }}>
            {v}
          </Typography.Text>
        ) : (
          <Typography.Text type="secondary">-</Typography.Text>
        ),
    },
    {
      title: t('common.status'),
      dataIndex: 'status',
      width: 132,
      render: statusTag,
    },
    {
      title: t('tickets.updated_at'),
      dataIndex: 'updated_at',
      width: 170,
      render: (v: string) => format.timestamp(v),
    },
    {
      title: t('common.actions'),
      width: canReply ? 174 : 108,
      fixed: 'right' as const,
      render: (_: unknown, row: TicketItem) => (
        <Button
          size="small"
          icon={canReply ? <MessageOutlined /> : <EyeOutlined />}
          onClick={() => openDetail(row)}
        >
          {canReply ? t('tickets.handle') : t('common.view')}
        </Button>
      ),
    },
  ];

  return (
    <Space direction="vertical" size={14} style={{ width: '100%' }}>
      {isReadOnlySupport && (
        <Alert
          type="info"
          showIcon
          title={t('tickets.read_only_desc')}
        />
      )}

      <Card
        styles={{ title: { flex: '1 1 auto', whiteSpace: 'normal' } }}
        title={
          <Space wrap>
            <CustomerServiceOutlined />
            <span>{isAdminMode ? t('tickets.admin_title') : t('tickets.my_title')}</span>
            {isReadOnlySupport && <Tag color="cyan">{t('tickets.read_only')}</Tag>}
          </Space>
        }
        extra={
          <Space wrap>
            <Button
              icon={<ReloadOutlined />}
              onClick={refresh} loading={loading}
            >
              {t('common.refresh')}
            </Button>
            {!isAdminMode && (
              <Button
                type="primary"
                icon={<PlusOutlined />}
                onClick={() => {
                  createForm.resetFields();
                  createForm.setFieldsValue({ category: 'general' });
                  setCreateOpen(true);
                }}
              >
                {t('tickets.create')}
              </Button>
            )}
          </Space>
        }
      >
        <div
          style={{
            display: 'flex',
            flexDirection: isMobile ? 'column' : 'row',
            flexWrap: 'wrap',
            gap: 8,
            marginBottom: 14,
          }}
        >
          <Select
            allowClear
            placeholder={t('tickets.filter_status')}
            style={{ width: isMobile ? '100%' : 162 }}
            value={statusFilter}
            onChange={(v) => {
              setStatusFilter(v);
              setPage(1);
            }}
            options={Object.entries(statuses).map(([value, { label }]) => ({ value, label }))}
          />
          {isAdminMode && (
            <>
              <Select
                allowClear
                placeholder={t('tickets.filter_category')}
                style={{ width: isMobile ? '100%' : 255 }}
                value={categoryFilter}
                onChange={(v) => {
                  setCategoryFilter(v);
                  setPage(1);
                }}
                options={categoryOptions}
              />
              <Input.Search
                allowClear
                placeholder={t('tickets.search')}
                style={{ width: isMobile ? '100%' : 390, maxWidth: '100%' }}
                value={keyword}
                onChange={(e) => setKeyword(e.target.value)}
                onSearch={(v) => {
                  setPage(1);
                  setSearch(v.trim());
                }}
              />
            </>
          )}
        </div>

        {loadFailed ? (
          <Alert
            type="error"
            title={t('common.action_failed')}
            action={<Button size="small" onClick={refresh}>{t('common.try_again')}</Button>}
          />
        ) : isMobile ? (
          <MobileCardList
            loading={loading}
            rowKey="id"
            dataSource={tickets}
            pagination={{
              current: page,
              pageSize: 20,
              total,
              onChange: setPage,
            }}
            renderCard={(row: TicketItem) => (
              <MobileCard
                title={<Typography.Text code style={{ fontSize: 12 }}>{row.ticket_no}</Typography.Text>}
                extra={statusTag(row.status)}
              >
                <CardRow label={t('tickets.subject')}>
                  <span style={{ wordBreak: 'break-word' }}>{row.subject}</span>
                </CardRow>
                <CardRow label={t('tickets.category')}>
                  <Tag style={{ margin: 0, whiteSpace: 'normal' }}>{categoryLabel(row.category)}</Tag>
                </CardRow>
                {isAdminMode && (
                  <CardRow label={t('tickets.submitter')}>
                    <span style={{ wordBreak: 'break-all' }}>
                      {row.user_email || `UID:${row.user_id}`}
                      {row.org_name ? ` · ${row.org_name}` : ''}
                    </span>
                  </CardRow>
                )}
                <CardRow label={t('tickets.updated_at')}>{format.timestamp(row.updated_at)}</CardRow>
                <CardActions>
                  <Button
                    size="small"
                    icon={canReply ? <MessageOutlined /> : <EyeOutlined />}
                    onClick={() => openDetail(row)}
                  >
                    {canReply ? t('tickets.handle') : t('common.view')}
                  </Button>
                </CardActions>
              </MobileCard>
            )}
          />
        ) : (
          <Table
            loading={loading}
            rowKey="id"
            dataSource={tickets}
            scroll={{ x: isAdminMode ? 1360 : 1150 }}
            pagination={{
              current: page,
              pageSize: 20,
              total,
              onChange: setPage,
            }}
            columns={columns}
          />
        )}
      </Card>

      <Modal
        title={t('tickets.create')}
        open={createOpen}
        confirmLoading={createSubmitting}
        onCancel={() => setCreateOpen(false)}
        onOk={onCreateTicket}
      >
        <Form form={createForm} layout="vertical" initialValues={{ category: 'general' }}>
          <Form.Item name="category" label={t('tickets.category')} rules={[{ required: true }]}>
            <Select options={categoryOptions} />
          </Form.Item>
          <Form.Item name="subject" label={t('tickets.subject')} rules={[{ required: true, whitespace: true, message: t('tickets.subject_required') }]}>
            <Input maxLength={200} placeholder={t('tickets.subject_hint')} />
          </Form.Item>
          <Form.Item name="related_log_id" label={t('tickets.related_log_optional')}>
            <Input maxLength={128} placeholder={t('tickets.related_log_hint')} />
          </Form.Item>
          <Form.Item name="content" label={t('tickets.content')} rules={[{ required: true, whitespace: true, message: t('tickets.content_required') }]}>
            <Input.TextArea rows={4} maxLength={4000} showCount placeholder={t('tickets.content_hint')} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={detailTicket ? `${detailTicket.ticket_no} · ${detailTicket.subject}` : t('tickets.detail')}
        open={Boolean(detailTicket)}
        width={isMobile ? 'calc(100vw - 24px)' : 680}
        onCancel={() => setDetailTicket(null)}
        footer={
          canReply && detailTicket ? (
            <Space wrap>
              <Button onClick={() => setDetailTicket(null)}>{t('common.close')}</Button>
              {detailTicket.status !== 'closed' && (
                <Button loading={replySubmitting} onClick={() => void onUpdateStatus('closed')}>
                  {t('tickets.close')}
                </Button>
              )}
              <Button type="primary" loading={replySubmitting} onClick={() => void onSubmitReply()}>
                {t('tickets.save_reply')}
              </Button>
            </Space>
          ) : (
            <Button onClick={() => setDetailTicket(null)}>{t('common.close')}</Button>
          )
        }
      >
        {detailTicket && (
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            <Descriptions size="small" bordered column={isMobile ? 1 : 2}>
              <Descriptions.Item label={t('tickets.no')}>{detailTicket.ticket_no}</Descriptions.Item>
              <Descriptions.Item label={t('common.status')}>
                {statusTag(detailTicket.status)}
              </Descriptions.Item>
              <Descriptions.Item label={t('tickets.category')}>
                {categoryLabel(detailTicket.category)}
              </Descriptions.Item>
              <Descriptions.Item label={t('tickets.submitted_at')}>{format.timestamp(detailTicket.created_at)}</Descriptions.Item>
              {isAdminMode && (
                <>
                  <Descriptions.Item label={t('tickets.submitter')}>
                    {detailTicket.user_email || `UID:${detailTicket.user_id}`}
                  </Descriptions.Item>
                  <Descriptions.Item label={t('tickets.organization')}>
                    {detailTicket.org_name || t('tickets.org_id', { id: detailTicket.org_id })}
                  </Descriptions.Item>
                </>
              )}
              <Descriptions.Item label={t('tickets.related_log')} span={isMobile ? 1 : 2}>
                {detailTicket.related_log_id ? (
                  <Space wrap>
                    <Typography.Text copyable style={{ fontFamily: 'monospace' }}>
                      {detailTicket.related_log_id}
                    </Typography.Text>
                    {isAdminMode && (
                      <Button
                        size="small"
                        type="link"
                        onClick={() => {
                          setDetailTicket(null);
                          navigate(`/${adminPath}/logs`);
                        }}
                      >
                        {t('tickets.open_logs')}
                      </Button>
                    )}
                  </Space>
                ) : (
                  '-'
                )}
              </Descriptions.Item>
            </Descriptions>

            <Card size="small" title={t('tickets.content')}>
              <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', marginBottom: 0 }}>
                {detailTicket.content}
              </Typography.Paragraph>
            </Card>

            {detailTicket.admin_reply && !canReply && (
              <Card
                size="small"
                title={`${t('tickets.support_reply')} ${detailTicket.replied_at ? `(${format.timestamp(detailTicket.replied_at)})` : ''}`}
              >
                <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', marginBottom: 0 }}>
                  {detailTicket.admin_reply}
                </Typography.Paragraph>
              </Card>
            )}

            {canReply && (
              <Form form={replyForm} layout="vertical">
                <Form.Item name="status" label={t('tickets.update_status')}>
                  <Select
                    options={[
                      { value: 'replied', label: statuses.replied.label },
                      { value: 'open', label: t('tickets.keep_open') },
                      { value: 'closed', label: t('tickets.close') },
                    ]}
                  />
                </Form.Item>
                <Form.Item name="admin_reply" label={t('tickets.admin_reply')} rules={[{ required: true, whitespace: true, message: t('tickets.reply_required') }]}>
                  <Input.TextArea rows={3} maxLength={4000} showCount placeholder={t('tickets.reply_hint')} />
                </Form.Item>
              </Form>
            )}
          </Space>
        )}
      </Modal>
    </Space>
  );
};

export default SupportTicketsPage;
