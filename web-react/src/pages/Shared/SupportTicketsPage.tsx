import React, { useCallback, useEffect, useState } from 'react';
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
import { formatApiDateTime } from '../../utils/timedisplay';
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

const STATUS_META: Record<string, { color: string; label: string }> = {
  open: { color: 'orange', label: '待处理' },
  replied: { color: 'blue', label: '已回复' },
  closed: { color: 'default', label: '已关闭' },
};

const CATEGORY_LABELS: Record<string, string> = {
  general: '常规咨询',
  billing: '计费与账单',
  api: '接口调用报错',
  model: '模型接入/效果',
  account: '账号与团队',
  other: '其他问题',
};

export const SupportTicketsPage: React.FC<{ mode: 'user' | 'admin' }> = ({ mode }) => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const navigate = useNavigate();
  const user = useAuthStore((s) => s.user);
  const { settings } = useSettingsStore();
  const adminPath = settings?.site?.admin_path || localStorage.getItem('laiai_admin_path') || 'admin';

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

  const fetchTickets = useCallback(
    async (p = page, st = statusFilter, cat = categoryFilter, q = keyword) => {
      setLoading(true);
      try {
        const endpoint = isAdminMode ? '/admin/tickets' : '/tickets';
        const res: any = await coreApi.get(endpoint, {
          params: {
            page: p,
            page_size: 20,
            ...(st ? { status: st } : {}),
            ...(isAdminMode && cat ? { category: cat } : {}),
            ...(isAdminMode && q.trim() ? { q: q.trim() } : {}),
          },
        });
        setTickets(Array.isArray(res?.tickets) ? res.tickets : []);
        setTotal(Number(res?.total || 0));
      } finally {
        setLoading(false);
      }
    },
    [isAdminMode, page, statusFilter, categoryFilter, keyword],
  );

  useEffect(() => {
    void fetchTickets(1, statusFilter, categoryFilter, keyword);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAdminMode, user?.org_id]);

  const onCreateTicket = async () => {
    const vals = await createForm.validateFields();
    setCreateSubmitting(true);
    try {
      await coreApi.post('/tickets', {
        category: vals.category || 'general',
        subject: String(vals.subject || '').trim(),
        related_log_id: String(vals.related_log_id || '').trim(),
        content: String(vals.content || '').trim(),
      });
      message.success(t('tickets.created', '工单已提交'));
      setCreateOpen(false);
      createForm.resetFields();
      setPage(1);
      await fetchTickets(1, statusFilter, categoryFilter, keyword);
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
    const vals = await replyForm.validateFields();
    setReplySubmitting(true);
    try {
      const res: any = await coreApi.post(`/admin/tickets/${detailTicket.id}/reply`, {
        admin_reply: String(vals.admin_reply || '').trim(),
        status: vals.status || 'replied',
      });
      message.success(t('tickets.replied', '工单回复已保存'));
      const updated = res?.ticket || detailTicket;
      setDetailTicket({ ...detailTicket, ...updated });
      await fetchTickets(page, statusFilter, categoryFilter, keyword);
    } finally {
      setReplySubmitting(false);
    }
  };

  const onUpdateStatus = async (status: string) => {
    if (!detailTicket || !canReply) return;
    setReplySubmitting(true);
    try {
      const res: any = await coreApi.patch(`/admin/tickets/${detailTicket.id}/status`, { status });
      message.success(t('tickets.status_updated', '工单状态已更新'));
      const updated = res?.ticket || detailTicket;
      setDetailTicket({ ...detailTicket, ...updated });
      await fetchTickets(page, statusFilter, categoryFilter, keyword);
    } finally {
      setReplySubmitting(false);
    }
  };

  const columns: any[] = [
    {
      title: t('tickets.no', '工单号'),
      dataIndex: 'ticket_no',
      width: 130,
      render: (v: string) => <Typography.Text code>{v}</Typography.Text>,
    },
    ...(isAdminMode
      ? [
          {
            title: t('tickets.submitter', '提交用户 / 组织'),
            key: 'submitter',
            width: 210,
            render: (_: unknown, r: TicketItem) => (
              <div style={{ lineHeight: 1.35 }}>
                <div>{r.user_email || `UID:${r.user_id}`}</div>
                <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                  {[r.org_name || `Org#${r.org_id}`, r.user_display_name].filter(Boolean).join(' · ')}
                </Typography.Text>
              </div>
            ),
          },
        ]
      : []),
    {
      title: t('tickets.category', '分类'),
      dataIndex: 'category',
      width: 120,
      render: (v: string) => <Tag>{CATEGORY_LABELS[v] || v || 'general'}</Tag>,
    },
    {
      title: t('tickets.subject', '主题'),
      dataIndex: 'subject',
      ellipsis: true,
    },
    {
      title: t('tickets.related_log', '关联请求/任务 ID'),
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
      title: t('common.status', '状态'),
      dataIndex: 'status',
      width: 96,
      render: (v: string) => {
        const meta = STATUS_META[v] || { color: 'default', label: v };
        return <Tag color={meta.color}>{meta.label}</Tag>;
      },
    },
    {
      title: t('common.updated_at', '更新时间'),
      dataIndex: 'updated_at',
      width: 170,
      render: (v: string) => formatApiDateTime(v),
    },
    {
      title: t('common.actions', '操作'),
      width: canReply ? 140 : 100,
      fixed: 'right' as const,
      render: (_: unknown, row: TicketItem) => (
        <Button
          size="small"
          icon={canReply ? <MessageOutlined /> : <EyeOutlined />}
          onClick={() => openDetail(row)}
        >
          {canReply ? t('tickets.handle', '查看 / 回复') : t('tickets.view', '查看')}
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
          title="客服支持只读模式：当前账号可跨租户查看工单与调用/任务日志用于排查，无权更改渠道、模型、资金或系统设置。"
        />
      )}

      <Card
        title={
          <Space>
            <CustomerServiceOutlined />
            <span>{isAdminMode ? t('menu.admin_tickets', '客服工单只读台') : t('menu.tickets', '我的客服工单')}</span>
            {isReadOnlySupport && <Tag color="cyan">Support 只读</Tag>}
          </Space>
        }
        extra={
          <Space>
            <Button
              icon={<ReloadOutlined />}
              onClick={() => void fetchTickets(page, statusFilter, categoryFilter, keyword)}
            >
              {t('common.refresh', '刷新')}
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
                {t('tickets.create', '提交工单')}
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
            placeholder={t('tickets.filter_status', '工单状态')}
            style={{ width: isMobile ? '100%' : 130 }}
            value={statusFilter}
            onChange={(v) => {
              setStatusFilter(v);
              setPage(1);
              void fetchTickets(1, v, categoryFilter, keyword);
            }}
            options={[
              { value: 'open', label: '待处理' },
              { value: 'replied', label: '已回复' },
              { value: 'closed', label: '已关闭' },
            ]}
          />
          {isAdminMode && (
            <>
              <Select
                allowClear
                placeholder={t('tickets.filter_category', '问题分类')}
                style={{ width: isMobile ? '100%' : 150 }}
                value={categoryFilter}
                onChange={(v) => {
                  setCategoryFilter(v);
                  setPage(1);
                  void fetchTickets(1, statusFilter, v, keyword);
                }}
                options={Object.entries(CATEGORY_LABELS).map(([k, label]) => ({ value: k, label }))}
              />
              <Input.Search
                allowClear
                placeholder="工单号 / 主题 / 请求ID / 用户邮箱或UID"
                style={{ width: isMobile ? '100%' : 290 }}
                value={keyword}
                onChange={(e) => setKeyword(e.target.value)}
                onSearch={(v) => {
                  setPage(1);
                  void fetchTickets(1, statusFilter, categoryFilter, v);
                }}
              />
            </>
          )}
        </div>

        {isMobile ? (
          <MobileCardList
            loading={loading}
            rowKey="id"
            dataSource={tickets}
            pagination={{
              current: page,
              pageSize: 20,
              total,
              onChange: (p) => {
                setPage(p);
                void fetchTickets(p, statusFilter, categoryFilter, keyword);
              },
            }}
            renderCard={(row: TicketItem) => {
              const meta = STATUS_META[row.status] || { color: 'default', label: row.status };
              return (
                <MobileCard
                  title={<Typography.Text code style={{ fontSize: 12 }}>{row.ticket_no}</Typography.Text>}
                  extra={<Tag color={meta.color}>{meta.label}</Tag>}
                >
                  <CardRow label={t('tickets.subject', '主题')}>
                    <span style={{ wordBreak: 'break-word' }}>{row.subject}</span>
                  </CardRow>
                  <CardRow label={t('tickets.category', '分类')}>
                    <Tag style={{ margin: 0 }}>{CATEGORY_LABELS[row.category] || row.category || 'general'}</Tag>
                  </CardRow>
                  {isAdminMode && (
                    <CardRow label={t('tickets.submitter', '提交用户')}>
                      <span style={{ wordBreak: 'break-all' }}>
                        {row.user_email || `UID:${row.user_id}`}
                        {row.org_name ? ` · ${row.org_name}` : ''}
                      </span>
                    </CardRow>
                  )}
                  <CardRow label={t('common.updated_at', '更新时间')}>{formatApiDateTime(row.updated_at)}</CardRow>
                  <CardActions>
                    <Button
                      size="small"
                      icon={canReply ? <MessageOutlined /> : <EyeOutlined />}
                      onClick={() => openDetail(row)}
                    >
                      {canReply ? t('tickets.handle', '查看 / 回复') : t('tickets.view', '查看')}
                    </Button>
                  </CardActions>
                </MobileCard>
              );
            }}
          />
        ) : (
          <Table
            loading={loading}
            rowKey="id"
            dataSource={tickets}
            scroll={{ x: 960 }}
            pagination={{
              current: page,
              pageSize: 20,
              total,
              onChange: (p) => {
                setPage(p);
                void fetchTickets(p, statusFilter, categoryFilter, keyword);
              },
            }}
            columns={columns}
          />
        )}
      </Card>

      <Modal
        title={t('tickets.create', '提交工单')}
        open={createOpen}
        confirmLoading={createSubmitting}
        onCancel={() => setCreateOpen(false)}
        onOk={onCreateTicket}
      >
        <Form form={createForm} layout="vertical" initialValues={{ category: 'general' }}>
          <Form.Item name="category" label={t('tickets.category', '问题分类')} rules={[{ required: true }]}>
            <Select options={Object.entries(CATEGORY_LABELS).map(([k, label]) => ({ value: k, label }))} />
          </Form.Item>
          <Form.Item name="subject" label={t('tickets.subject', '工单标题')} rules={[{ required: true, message: '请输入问题标题' }]}>
            <Input maxLength={200} placeholder="简要描述遇到的问题" />
          </Form.Item>
          <Form.Item name="related_log_id" label={t('tickets.related_log', '关联请求 / 任务 ID（可选）')}>
            <Input maxLength={128} placeholder="方便客服快速定位对应调用日志" />
          </Form.Item>
          <Form.Item name="content" label={t('tickets.content', '问题描述')} rules={[{ required: true, message: '请输入详细问题描述' }]}>
            <Input.TextArea rows={4} maxLength={4000} showCount placeholder="请填写复现步骤、报错信息或诉求" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={detailTicket ? `${detailTicket.ticket_no} · ${detailTicket.subject}` : '工单详情'}
        open={Boolean(detailTicket)}
        width={isMobile ? 'calc(100vw - 24px)' : 680}
        onCancel={() => setDetailTicket(null)}
        footer={
          canReply && detailTicket ? (
            <Space>
              <Button onClick={() => setDetailTicket(null)}>{t('common.close', '关闭')}</Button>
              {detailTicket.status !== 'closed' && (
                <Button loading={replySubmitting} onClick={() => void onUpdateStatus('closed')}>
                  标记关闭
                </Button>
              )}
              <Button type="primary" loading={replySubmitting} onClick={() => void onSubmitReply()}>
                保存回复
              </Button>
            </Space>
          ) : (
            <Button onClick={() => setDetailTicket(null)}>{t('common.close', '关闭')}</Button>
          )
        }
      >
        {detailTicket && (
          <Space direction="vertical" size={14} style={{ width: '100%' }}>
            <Descriptions size="small" bordered column={isMobile ? 1 : 2}>
              <Descriptions.Item label="工单号">{detailTicket.ticket_no}</Descriptions.Item>
              <Descriptions.Item label="状态">
                <Tag color={(STATUS_META[detailTicket.status] || { color: 'default' }).color}>
                  {(STATUS_META[detailTicket.status] || { label: detailTicket.status }).label}
                </Tag>
              </Descriptions.Item>
              <Descriptions.Item label="分类">
                {CATEGORY_LABELS[detailTicket.category] || detailTicket.category}
              </Descriptions.Item>
              <Descriptions.Item label="提交时间">{formatApiDateTime(detailTicket.created_at)}</Descriptions.Item>
              {isAdminMode && (
                <>
                  <Descriptions.Item label="提交用户">
                    {detailTicket.user_email || `UID:${detailTicket.user_id}`}
                  </Descriptions.Item>
                  <Descriptions.Item label="所属组织">
                    {detailTicket.org_name || `Org#${detailTicket.org_id}`}
                  </Descriptions.Item>
                </>
              )}
              <Descriptions.Item label="关联请求/任务 ID" span={isMobile ? 1 : 2}>
                {detailTicket.related_log_id ? (
                  <Space>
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
                        前往调用日志排查
                      </Button>
                    )}
                  </Space>
                ) : (
                  '-'
                )}
              </Descriptions.Item>
            </Descriptions>

            <Card size="small" title="问题描述">
              <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', marginBottom: 0 }}>
                {detailTicket.content}
              </Typography.Paragraph>
            </Card>

            {detailTicket.admin_reply && !canReply && (
              <Card
                size="small"
                title={`官方回复 ${detailTicket.replied_at ? `(${formatApiDateTime(detailTicket.replied_at)})` : ''}`}
              >
                <Typography.Paragraph style={{ whiteSpace: 'pre-wrap', marginBottom: 0 }}>
                  {detailTicket.admin_reply}
                </Typography.Paragraph>
              </Card>
            )}

            {canReply && (
              <Form form={replyForm} layout="vertical">
                <Form.Item name="status" label="更新状态">
                  <Select
                    options={[
                      { value: 'replied', label: '已回复' },
                      { value: 'open', label: '保持待处理' },
                      { value: 'closed', label: '关闭工单' },
                    ]}
                  />
                </Form.Item>
                <Form.Item name="admin_reply" label="管理员回复" rules={[{ required: true, message: '请输入回复内容' }]}>
                  <Input.TextArea rows={3} maxLength={4000} showCount placeholder="输入处理结论或指引" />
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
