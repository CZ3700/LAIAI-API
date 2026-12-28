import React, { useCallback, useEffect, useState } from 'react';
import {
  Alert,
  Button,
  DatePicker,
  Divider,
  Form,
  Grid,
  Image,
  Input,
  Modal,
  Popconfirm,
  Radio,
  Select,
  Space,
  Switch,
  Table,
  Tag,
  Tooltip,
  Typography,
  message,
} from 'antd';
import {
  BankOutlined,
  CheckOutlined,
  CloseOutlined,
  DeleteOutlined,
  EditOutlined,
  FilePdfOutlined,
  PlusOutlined,
  ReloadOutlined,
  StarFilled,
  StarOutlined,
  UserOutlined,
} from '@ant-design/icons';
import dayjs, { type Dayjs } from 'dayjs';
import request from '../utils/request';
import { useThemeStore } from '../store/theme';
import MobileCardList, { MobileCard, CardRow, CardActions } from './MobileCardList';
import KycDocUploadField from './KycDocUploadField';

const { Text } = Typography;

export interface UserKycRecord {
  id: number;
  user_id: number;
  kyc_type: 'personal' | 'enterprise';
  status: 'pending' | 'approved' | 'rejected';
  is_default: number;
  real_name?: string;
  id_doc_type?: string;
  id_doc_number?: string;
  personal_email?: string;
  personal_phone?: string;
  id_doc_front_url?: string;
  id_doc_back_url?: string;
  company_name?: string;
  company_doc_type?: string;
  company_doc_number?: string;
  company_email?: string;
  company_phone?: string;
  business_license_url?: string;
  tax_registration_url?: string;
  legal_notarization_url?: string;
  validity_type: 'long_term' | 'fixed';
  expire_at?: string | null;
  reject_reason?: string;
  admin_remark?: string;
  submitted_at?: string | null;
  reviewed_at?: string | null;
  created_at?: string;
}

const STATUS_META: Record<string, { label: string; color: string }> = {
  pending: { label: '审核中', color: 'processing' },
  approved: { label: '已通过', color: 'success' },
  rejected: { label: '已驳回', color: 'error' },
};

const ID_DOC_OPTIONS = [
  { value: 'id_card', label: '居民身份证' },
  { value: 'passport', label: '护照' },
  { value: 'driver_license', label: '驾驶证' },
  { value: 'other', label: '其他证件' },
];

const COMPANY_DOC_OPTIONS = [
  { value: 'unified_social_credit_code', label: '统一社会信用代码' },
  { value: 'business_license', label: '营业执照注册号' },
  { value: 'organization_code', label: '组织机构代码' },
  { value: 'other', label: '其他企业证件' },
];

const ID_DOC_LABEL_MAP: Record<string, string> = Object.fromEntries(ID_DOC_OPTIONS.map((o) => [o.value, o.label]));
const COMPANY_DOC_LABEL_MAP: Record<string, string> = Object.fromEntries(COMPANY_DOC_OPTIONS.map((o) => [o.value, o.label]));

interface KycFormValues {
  kyc_type: 'personal' | 'enterprise';
  status: 'pending' | 'approved' | 'rejected';
  real_name?: string;
  id_doc_type?: string;
  id_doc_number?: string;
  personal_email?: string;
  personal_phone?: string;
  id_doc_front_url?: string;
  id_doc_back_url?: string;
  company_name?: string;
  company_doc_type?: string;
  company_doc_number?: string;
  company_email?: string;
  company_phone?: string;
  business_license_url?: string;
  tax_registration_url?: string;
  legal_notarization_url?: string;
  validity_type: 'long_term' | 'fixed';
  expire_at?: Dayjs | null;
  reject_reason?: string;
  admin_remark?: string;
  is_default?: boolean;
}

export interface UserKycListManagerProps {
  userId: string | number;
  username?: string;
  onKycCountChange?: (count: number) => void;
}

export const UserKycListManager: React.FC<UserKycListManagerProps> = ({
  userId,
  username,
  onKycCountChange,
}) => {
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const { themeMode } = useThemeStore();
  const isLight = themeMode === 'light';

  const [list, setList] = useState<UserKycRecord[]>([]);
  const [loading, setLoading] = useState(false);
  const [modalOpen, setModalOpen] = useState(false);
  const [editingItem, setEditingItem] = useState<UserKycRecord | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [rejectTarget, setRejectTarget] = useState<UserKycRecord | null>(null);
  const [rejectReason, setRejectReason] = useState('');

  const [form] = Form.useForm<KycFormValues>();
  const activeKycType = Form.useWatch('kyc_type', form);
  const activeValidityType = Form.useWatch('validity_type', form);
  const activeIdDocType = Form.useWatch('id_doc_type', form);

  const loadList = useCallback(async () => {
    if (!userId) return;
    setLoading(true);
    try {
      const res: any = await request.get(`/users/${userId}/kyc`);
      const arr: UserKycRecord[] = Array.isArray(res) ? res : Array.isArray(res?.data) ? res.data : [];
      arr.sort((a, b) => Number(a.id) - Number(b.id));
      setList(arr);
      onKycCountChange?.(arr.length);
    } catch {
      setList([]);
      onKycCountChange?.(0);
    } finally {
      setLoading(false);
    }
  }, [userId, onKycCountChange]);

  useEffect(() => {
    void loadList();
  }, [loadList]);

  const handleOpenAdd = (type: 'personal' | 'enterprise') => {
    setEditingItem(null);
    form.resetFields();
    form.setFieldsValue({
      kyc_type: type,
      status: 'approved',
      validity_type: 'long_term',
      id_doc_type: 'id_card',
      company_doc_type: 'unified_social_credit_code',
      is_default: list.length === 0,
    });
    setModalOpen(true);
  };

  const handleOpenEdit = (item: UserKycRecord) => {
    setEditingItem(item);
    form.resetFields();
    form.setFieldsValue({
      kyc_type: item.kyc_type || 'personal',
      status: item.status || 'approved',
      real_name: item.real_name || undefined,
      id_doc_type: item.id_doc_type || 'id_card',
      id_doc_number: item.id_doc_number || undefined,
      personal_email: item.personal_email || undefined,
      personal_phone: item.personal_phone || undefined,
      id_doc_front_url: item.id_doc_front_url || undefined,
      id_doc_back_url: item.id_doc_back_url || undefined,
      company_name: item.company_name || undefined,
      company_doc_type: item.company_doc_type || 'unified_social_credit_code',
      company_doc_number: item.company_doc_number || undefined,
      company_email: item.company_email || undefined,
      company_phone: item.company_phone || undefined,
      business_license_url: item.business_license_url || undefined,
      tax_registration_url: item.tax_registration_url || undefined,
      legal_notarization_url: item.legal_notarization_url || undefined,
      validity_type: item.validity_type || 'long_term',
      expire_at: item.expire_at ? dayjs(item.expire_at) : null,
      reject_reason: item.reject_reason || undefined,
      admin_remark: item.admin_remark || undefined,
      is_default: Boolean(item.is_default),
    });
    setModalOpen(true);
  };

  const handleSubmitModal = async () => {
    try {
      const vals = await form.validateFields();
      setSubmitting(true);
      const payload = {
        ...vals,
        expire_at: vals.validity_type === 'fixed' && vals.expire_at ? vals.expire_at.toISOString() : '',
      };
      if (editingItem) {
        await request.put(`/users/${userId}/kyc/${editingItem.id}`, payload);
        message.success('实名记录已更新');
      } else {
        await request.post(`/users/${userId}/kyc`, payload);
        message.success('已新增实名记录');
      }
      setModalOpen(false);
      await loadList();
    } catch {
      // handled by form validation or interceptor
    } finally {
      setSubmitting(false);
    }
  };

  const handleSetDefault = async (item: UserKycRecord) => {
    await request.post(`/users/${userId}/kyc/${item.id}/default`);
    message.success('已设为默认主体');
    setList((prev) => prev.map((k) => ({ ...k, is_default: k.id === item.id ? 1 : 0 })));
  };

  const handleQuickApprove = async (item: UserKycRecord) => {
    await request.put(`/users/${userId}/kyc/${item.id}`, { status: 'approved', reject_reason: '' });
    message.success('已通过实名认证');
    await loadList();
  };

  const handleOpenQuickReject = (item: UserKycRecord) => {
    setRejectTarget(item);
    setRejectReason(item.reject_reason || '');
  };

  const handleConfirmQuickReject = async () => {
    if (!rejectTarget) return;
    await request.put(`/users/${userId}/kyc/${rejectTarget.id}`, {
      status: 'rejected',
      reject_reason: rejectReason.trim(),
    });
    message.success('已驳回实名认证');
    setRejectTarget(null);
    setRejectReason('');
    await loadList();
  };

  const handleDelete = async (item: UserKycRecord) => {
    await request.delete(`/users/${userId}/kyc/${item.id}`);
    message.success('实名记录已删除');
    await loadList();
  };

  const renderAttachments = (r: UserKycRecord) => {
    const docs: Array<{ label: string; url?: string | null }> =
      r.kyc_type === 'enterprise'
        ? [
            { label: '营业执照', url: r.business_license_url },
            { label: '税务登记', url: r.tax_registration_url },
            { label: '法务公证', url: r.legal_notarization_url },
          ]
        : [
            { label: '正面', url: r.id_doc_front_url },
            { label: '反面', url: r.id_doc_back_url },
          ];
    const validDocs = docs.filter((d): d is { label: string; url: string } => Boolean(d.url));
    if (validDocs.length === 0) {
      return <Text type="secondary" style={{ fontSize: 12 }}>无附件</Text>;
    }
    return (
      <Image.PreviewGroup>
        <Space size={6} wrap>
          {validDocs.map((d) => {
            const isPdf = /\.pdf($|\?)/i.test(d.url);
            if (isPdf) {
              return (
                <a
                  key={d.label}
                  href={d.url}
                  target="_blank"
                  rel="noopener noreferrer"
                  style={{ display: 'inline-flex', alignItems: 'center', gap: 2, fontSize: 12 }}
                >
                  <FilePdfOutlined style={{ color: '#ff4d4f' }} />
                  {d.label}
                </a>
              );
            }
            return (
              <div key={d.label} style={{ textAlign: 'center', display: 'inline-block' }}>
                <Image
                  src={d.url}
                  width={38}
                  height={28}
                  style={{ borderRadius: 4, objectFit: 'cover', border: '1px solid rgba(140, 140, 140, 0.35)' }}
                />
                <div style={{ fontSize: 10, color: '#8c8c8c', transform: 'scale(0.85)', marginTop: -2 }}>
                  {d.label}
                </div>
              </div>
            );
          })}
        </Space>
      </Image.PreviewGroup>
    );
  };

  const renderSubject = (r: UserKycRecord) => {
    const isEnt = r.kyc_type === 'enterprise';
    const name = isEnt ? r.company_name || '-' : r.real_name || '-';
    const docType = isEnt
      ? COMPANY_DOC_LABEL_MAP[r.company_doc_type || ''] || r.company_doc_type || ''
      : ID_DOC_LABEL_MAP[r.id_doc_type || ''] || r.id_doc_type || '';
    const docNo = isEnt ? r.company_doc_number : r.id_doc_number;
    const email = isEnt ? r.company_email : r.personal_email;
    const phone = isEnt ? r.company_phone : r.personal_phone;
    return (
      <div style={{ lineHeight: 1.45 }}>
        <Space size={6} wrap>
          <Text strong>{name}</Text>
          {r.is_default === 1 && (
            <Tag color="gold" icon={<StarFilled />} style={{ margin: 0, fontSize: 11 }}>
              默认主体
            </Tag>
          )}
        </Space>
        {(docType || docNo) && (
          <div>
            <Text type="secondary" style={{ fontSize: 12, fontFamily: 'ui-monospace, monospace' }}>
              {[docType, docNo].filter(Boolean).join(' · ')}
            </Text>
          </div>
        )}
        {(email || phone) && (
          <div>
            <Text type="secondary" style={{ fontSize: 11 }}>
              {[email, phone].filter(Boolean).join(' / ')}
            </Text>
          </div>
        )}
      </div>
    );
  };

  const renderActions = (r: UserKycRecord) => (
    <Space size={4} wrap>
      {r.status !== 'approved' && (
        <>
          <Tooltip title="审核通过">
            <Button
              size="small"
              type="primary"
              ghost
              icon={<CheckOutlined />}
              style={{ color: '#52c41a', borderColor: '#52c41a' }}
              onClick={() => void handleQuickApprove(r)}
            />
          </Tooltip>
          <Tooltip title="审核驳回">
            <Button
              size="small"
              danger
              icon={<CloseOutlined />}
              onClick={() => handleOpenQuickReject(r)}
            />
          </Tooltip>
        </>
      )}
      {r.is_default !== 1 && (
        <Tooltip title="设为默认主体">
          <Button
            size="small"
            icon={<StarOutlined />}
            style={{ color: '#faad14', borderColor: '#ffe58f' }}
            onClick={() => void handleSetDefault(r)}
          />
        </Tooltip>
      )}
      <Tooltip title="编辑 / 审核">
        <Button size="small" icon={<EditOutlined />} onClick={() => handleOpenEdit(r)} />
      </Tooltip>
      <Popconfirm
        title="确认删除该条实名认证？"
        description="删除后将解除此实名绑定"
        onConfirm={() => void handleDelete(r)}
        okText="删除"
        cancelText="取消"
        okButtonProps={{ danger: true }}
      >
        <Tooltip title="删除">
          <Button size="small" danger icon={<DeleteOutlined />} />
        </Tooltip>
      </Popconfirm>
    </Space>
  );

  const renderMobileCard = (r: UserKycRecord) => {
    const st = STATUS_META[r.status] || { label: r.status, color: 'default' };
    return (
      <MobileCard
        title={
          <Space size={6} wrap>
            <Tag
              icon={r.kyc_type === 'enterprise' ? <BankOutlined /> : <UserOutlined />}
              color={r.kyc_type === 'enterprise' ? 'purple' : 'blue'}
              style={{ margin: 0 }}
            >
              {r.kyc_type === 'enterprise' ? '企业' : '个人'}
            </Tag>
            <Text strong>{r.kyc_type === 'enterprise' ? r.company_name || '-' : r.real_name || '-'}</Text>
            {r.is_default === 1 && <Tag color="gold" style={{ margin: 0, fontSize: 10 }}>默认</Tag>}
          </Space>
        }
        extra={<Tag color={st.color} style={{ margin: 0 }}>{st.label}</Tag>}
      >
        <CardRow label="证件信息">
          <Text style={{ fontSize: 12, fontFamily: 'ui-monospace, monospace' }}>
            {r.kyc_type === 'enterprise' ? r.company_doc_number || '-' : r.id_doc_number || '-'}
          </Text>
        </CardRow>
        <CardRow label="有效期">
          {r.validity_type === 'fixed' && r.expire_at ? dayjs(r.expire_at).format('YYYY-MM-DD') : '长期有效'}
        </CardRow>
        <CardRow label="证件附件">{renderAttachments(r)}</CardRow>
        {r.status === 'rejected' && r.reject_reason && (
          <div
            style={{
              padding: '6px 10px',
              borderRadius: 6,
              background: isLight ? '#fff2f0' : 'rgba(255, 77, 79, 0.1)',
              border: isLight ? '1px solid #ffccc7' : '1px solid rgba(255, 77, 79, 0.25)',
              fontSize: 12,
              color: '#ff4d4f',
              marginTop: 6,
            }}
          >
            <strong>驳回原因：</strong>{r.reject_reason}
          </div>
        )}
        {r.admin_remark && (
          <div
            style={{
              padding: '4px 8px',
              borderRadius: 4,
              background: isLight ? '#f5f5f5' : 'rgba(255, 255, 255, 0.04)',
              fontSize: 11,
              color: '#8c8c8c',
              marginTop: 6,
            }}
          >
            <strong>内部备注：</strong>{r.admin_remark}
          </div>
        )}
        <CardActions>{renderActions(r)}</CardActions>
      </MobileCard>
    );
  };

  return (
    <div style={{ marginTop: 8 }}>
      {/* Header Banner aligned with tkeapi UserKycListManager */}
      {isMobile ? (
        <div
          style={{
            marginBottom: 12,
            padding: '10px 12px',
            background: 'var(--ant-color-fill-quaternary)',
            borderRadius: 8,
            border: '1px solid var(--ant-color-border-secondary)',
          }}
        >
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', marginBottom: 4 }}>
            <div style={{ fontWeight: 600, fontSize: 14, display: 'flex', alignItems: 'center', gap: 6 }}>
              <span>实名主体信息列表</span>
              {list.length > 0 && <Tag color="blue" style={{ margin: 0, fontSize: 11 }}>{list.length} 条</Tag>}
            </div>
            <Button size="small" icon={<ReloadOutlined />} onClick={() => void loadList()} loading={loading}>
              刷新
            </Button>
          </div>
          <Text type="secondary" style={{ fontSize: 11, display: 'block', marginBottom: 10, lineHeight: 1.4 }}>
            支持同时保留个人与企业多条实名记录，属性完全独立隔离。
          </Text>
          <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}>
            <Button type="primary" icon={<PlusOutlined />} onClick={() => handleOpenAdd('personal')} style={{ width: '100%' }}>
              + 个人实名
            </Button>
            <Button
              style={{ borderColor: '#722ed1', color: '#722ed1', width: '100%' }}
              icon={<PlusOutlined />}
              onClick={() => handleOpenAdd('enterprise')}
            >
              + 企业实名
            </Button>
          </div>
        </div>
      ) : (
        <div
          style={{
            display: 'flex',
            justifyContent: 'space-between',
            alignItems: 'center',
            flexWrap: 'wrap',
            gap: 12,
            marginBottom: 16,
            padding: '10px 14px',
            background: 'var(--ant-color-fill-quaternary)',
            borderRadius: 8,
            border: '1px solid var(--ant-color-border-secondary)',
          }}
        >
          <div>
            <div style={{ fontWeight: 600, fontSize: 14, display: 'flex', alignItems: 'center', gap: 8 }}>
              <span>实名主体信息列表</span>
              {list.length > 0 && <Tag color="blue" style={{ margin: 0 }}>{list.length} 条记录</Tag>}
            </div>
            <Text type="secondary" style={{ fontSize: 12 }}>
              每个用户无论是个人还是企业只能有 1 个默认主体；管理端可为用户维护实名信息与审核状态。
            </Text>
          </div>
          <Space wrap>
            <Button type="primary" icon={<PlusOutlined />} onClick={() => handleOpenAdd('personal')}>
              添加个人实名
            </Button>
            <Button
              style={{ borderColor: '#722ed1', color: '#722ed1' }}
              icon={<PlusOutlined />}
              onClick={() => handleOpenAdd('enterprise')}
            >
              添加企业实名
            </Button>
            <Button icon={<ReloadOutlined />} onClick={() => void loadList()} loading={loading}>
              刷新
            </Button>
          </Space>
        </div>
      )}

      {isMobile ? (
        list.length === 0 && !loading ? (
          <div
            style={{
              padding: '24px 16px',
              textAlign: 'center',
              background: isLight ? '#fafafa' : 'rgba(255, 255, 255, 0.02)',
              borderRadius: 8,
              border: isLight ? '1px dashed #d9d9d9' : '1px dashed rgba(255, 255, 255, 0.15)',
            }}
          >
            <Text type="secondary" style={{ fontSize: 13, display: 'block', marginBottom: 12 }}>
              该用户暂无实名认证信息
            </Text>
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8, maxWidth: 300, margin: '0 auto' }}>
              <Button type="dashed" size="small" onClick={() => handleOpenAdd('personal')}>
                录入个人实名
              </Button>
              <Button type="dashed" size="small" onClick={() => handleOpenAdd('enterprise')}>
                录入企业实名
              </Button>
            </div>
          </div>
        ) : (
          <MobileCardList
            dataSource={list}
            loading={loading}
            rowKey="id"
            renderCard={renderMobileCard}
            pagination={list.length > 5 ? { pageSize: 5 } : false}
          />
        )
      ) : (
        <Table
          rowKey="id"
          dataSource={list}
          loading={loading}
          size="small"
          bordered
          scroll={{ x: 'max-content' }}
          pagination={list.length > 5 ? { pageSize: 5 } : false}
          locale={{
            emptyText: (
              <div style={{ padding: '24px 0', textAlign: 'center' }}>
                <Text type="secondary">该用户暂无实名认证信息</Text>
                <div style={{ marginTop: 12 }}>
                  <Space>
                    <Button type="dashed" size="small" onClick={() => handleOpenAdd('personal')}>
                      录入个人实名
                    </Button>
                    <Button type="dashed" size="small" onClick={() => handleOpenAdd('enterprise')}>
                      录入企业实名
                    </Button>
                  </Space>
                </div>
              </div>
            ),
          }}
          columns={[
            {
              title: '主体类型',
              dataIndex: 'kyc_type',
              width: 100,
              render: (v: string) => (
                <Tag
                  icon={v === 'enterprise' ? <BankOutlined /> : <UserOutlined />}
                  color={v === 'enterprise' ? 'purple' : 'blue'}
                  style={{ margin: 0 }}
                >
                  {v === 'enterprise' ? '企业' : '个人'}
                </Tag>
              ),
            },
            { title: '主体信息', key: 'subject', render: (_: unknown, r: UserKycRecord) => renderSubject(r) },
            { title: '证件附件', key: 'attachments', width: 150, render: (_: unknown, r: UserKycRecord) => renderAttachments(r) },
            {
              title: '有效期',
              key: 'validity',
              width: 120,
              render: (_: unknown, r: UserKycRecord) =>
                r.validity_type === 'fixed' && r.expire_at ? dayjs(r.expire_at).format('YYYY-MM-DD') : '长期有效',
            },
            {
              title: '审核状态',
              dataIndex: 'status',
              width: 100,
              render: (v: string) => {
                const st = STATUS_META[v] || { label: v, color: 'default' };
                return <Tag color={st.color} style={{ margin: 0 }}>{st.label}</Tag>;
              },
            },
            {
              title: '备注 / 驳回原因',
              key: 'remark',
              width: 190,
              render: (_: unknown, r: UserKycRecord) => (
                <div style={{ fontSize: 12, lineHeight: 1.4 }}>
                  {r.reject_reason && <div style={{ color: '#ff4d4f' }}>驳回：{r.reject_reason}</div>}
                  {r.admin_remark && <Text type="secondary">{r.admin_remark}</Text>}
                  {!r.reject_reason && !r.admin_remark && <Text type="secondary">-</Text>}
                </div>
              ),
            },
            {
              title: '操作',
              key: 'actions',
              width: 210,
              fixed: 'right',
              render: (_: unknown, r: UserKycRecord) => renderActions(r),
            },
          ]}
        />
      )}

      {/* Add / Edit KYC Modal */}
      <Modal
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
            {editingItem ? <EditOutlined style={{ color: '#1677ff' }} /> : <PlusOutlined style={{ color: '#52c41a' }} />}
            <span style={{ fontSize: isMobile ? 14 : 16 }}>
              {editingItem
                ? `编辑用户实名 (${editingItem.kyc_type === 'enterprise' ? '企业' : '个人'})`
                : '录入用户实名认证'}
            </span>
            {username && <Tag style={{ margin: 0 }}>{username}</Tag>}
          </div>
        }
        open={modalOpen}
        onCancel={() => setModalOpen(false)}
        onOk={() => void handleSubmitModal()}
        confirmLoading={submitting}
        okText="保存实名信息"
        cancelText="取消"
        width={isMobile ? 'calc(100vw - 20px)' : 720}
        style={isMobile ? { maxWidth: '100vw', top: 12, margin: '0 auto' } : undefined}
        styles={{
          body: isMobile
            ? { maxHeight: '76vh', overflowY: 'auto', padding: '8px 4px' }
            : { maxHeight: '80vh', overflowY: 'auto' },
        }}
        destroyOnHidden
      >
        <Form form={form} layout="vertical" style={{ marginTop: 8 }}>
          <Form.Item
            name="kyc_type"
            label="实名主体类型"
            rules={[{ required: true, message: '请选择实名类型' }]}
          >
            <Radio.Group
              optionType="button"
              buttonStyle="solid"
              style={{ width: '100%', display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 8 }}
            >
              <Radio.Button value="personal" style={{ textAlign: 'center', borderRadius: 6 }}>
                <UserOutlined style={{ marginRight: 4 }} />
                个人用户实名
              </Radio.Button>
              <Radio.Button value="enterprise" style={{ textAlign: 'center', borderRadius: 6 }}>
                <BankOutlined style={{ marginRight: 4 }} />
                企业(团体机构)用户实名
              </Radio.Button>
            </Radio.Group>
          </Form.Item>

          <Alert
            type="info"
            showIcon
            style={{ marginBottom: 16 }}
            title={
              activeKycType === 'enterprise'
                ? '正在录入企业实名属性。保存后将独立作为一条企业认证记录保留，与个人属性互不覆盖。'
                : '正在录入个人实名属性。保存后将独立作为一条个人认证记录保留，与企业属性互不覆盖。'
            }
          />

          {/* Blue-tinted Personal Box */}
          <div
            style={{
              display: activeKycType === 'enterprise' ? 'none' : 'block',
              background: isLight ? 'rgba(22, 119, 255, 0.02)' : 'rgba(22, 119, 255, 0.05)',
              border: isLight ? '1px solid rgba(22, 119, 255, 0.15)' : '1px solid rgba(22, 119, 255, 0.25)',
              borderRadius: 8,
              padding: isMobile ? '12px 10px 4px' : '16px 16px 4px',
              marginBottom: 16,
            }}
          >
            <div style={{ fontWeight: 600, color: '#1677ff', marginBottom: 12 }}>
              👤 个人身份说明属性
            </div>
            <Form.Item
              name="real_name"
              label="真实姓名"
              rules={activeKycType === 'enterprise' ? [] : [{ required: true, message: '请输入真实姓名' }]}
            >
              <Input placeholder="与个人有效身份证件一致的姓名" maxLength={64} />
            </Form.Item>
            <Form.Item
              name="id_doc_type"
              label="证件类型"
              rules={activeKycType === 'enterprise' ? [] : [{ required: true, message: '请选择证件类型' }]}
            >
              <Select placeholder="居民身份证 / 护照 / 驾驶证" options={ID_DOC_OPTIONS} />
            </Form.Item>
            <Form.Item
              name="id_doc_number"
              label="证件号码"
              rules={activeKycType === 'enterprise' ? [] : [{ required: true, message: '请输入证件号码' }]}
            >
              <Input placeholder="请输入个人有效身份证件号码" maxLength={64} />
            </Form.Item>
            <Form.Item
              name="personal_email"
              label="个人联系邮箱"
              rules={activeKycType === 'enterprise' ? [] : [{ type: 'email', message: '邮箱格式不正确' }]}
            >
              <Input placeholder="用于接收个人账单与通知的日常邮箱（选填）" maxLength={120} />
            </Form.Item>
            <Form.Item name="personal_phone" label="个人联系电话">
              <Input placeholder="手机号码（选填）" maxLength={32} />
            </Form.Item>

            <Divider dashed titlePlacement="start" plain style={{ fontSize: 12, color: '#8c8c8c' }}>
              个人证件附件扫描件（可选）
            </Divider>
            <Form.Item name="id_doc_front_url" style={{ marginBottom: 0 }}>
              <KycDocUploadField
                label={
                  activeIdDocType === 'passport'
                    ? '护照个人信息页'
                    : activeIdDocType === 'driver_license'
                    ? '驾驶证正面'
                    : '身份证人像面 / 证件正面'
                }
                docField="id_doc_front"
                targetUserId={String(userId)}
              />
            </Form.Item>
            {(activeIdDocType === 'id_card' || !activeIdDocType) && (
              <Form.Item name="id_doc_back_url" style={{ marginBottom: 0 }}>
                <KycDocUploadField
                  label="身份证国徽面 / 证件反面"
                  docField="id_doc_back"
                  targetUserId={String(userId)}
                />
              </Form.Item>
            )}
          </div>

          {/* Purple-tinted Enterprise Box */}
          <div
            style={{
              display: activeKycType === 'enterprise' ? 'block' : 'none',
              background: isLight ? 'rgba(114, 46, 209, 0.02)' : 'rgba(114, 46, 209, 0.06)',
              border: isLight ? '1px solid rgba(114, 46, 209, 0.15)' : '1px solid rgba(114, 46, 209, 0.3)',
              borderRadius: 8,
              padding: isMobile ? '12px 10px 4px' : '16px 16px 4px',
              marginBottom: 16,
            }}
          >
            <div style={{ fontWeight: 600, color: '#722ed1', marginBottom: 12 }}>
              🏢 企业主体说明属性
            </div>
            <Form.Item
              name="company_name"
              label="企业名称"
              rules={activeKycType === 'enterprise' ? [{ required: true, message: '请输入企业名称' }] : []}
            >
              <Input placeholder="营业执照上的企业完整全称" maxLength={120} />
            </Form.Item>
            <Form.Item
              name="company_doc_type"
              label="企业证件类型"
              rules={activeKycType === 'enterprise' ? [{ required: true, message: '请选择企业证件类型' }] : []}
            >
              <Select placeholder="请选择企业证件类型" options={COMPANY_DOC_OPTIONS} />
            </Form.Item>
            <Form.Item
              name="company_doc_number"
              label="企业证件号码"
              rules={activeKycType === 'enterprise' ? [{ required: true, message: '请输入企业证件号码' }] : []}
            >
              <Input placeholder="统一社会信用代码 / 企业证件号码" maxLength={64} />
            </Form.Item>
            <Form.Item
              name="company_email"
              label="企业联系邮箱"
              rules={activeKycType === 'enterprise' ? [{ type: 'email', message: '邮箱格式不正确' }] : []}
            >
              <Input placeholder="企业开票对接邮箱或业务通知邮箱（选填）" maxLength={120} />
            </Form.Item>
            <Form.Item name="company_phone" label="企业联系电话">
              <Input placeholder="企业前台电话 / 财务联系手机（选填）" maxLength={32} />
            </Form.Item>

            <Divider dashed titlePlacement="start" plain style={{ fontSize: 12, color: '#8c8c8c' }}>
              企业证照扫描件（可选）
            </Divider>
            <Form.Item name="business_license_url" style={{ marginBottom: 0 }}>
              <KycDocUploadField
                label="营业执照照片 / PDF"
                docField="business_license"
                targetUserId={String(userId)}
              />
            </Form.Item>
            <Form.Item name="legal_notarization_url" style={{ marginBottom: 0 }}>
              <KycDocUploadField
                label="企业法务公证材料 / 授权书"
                docField="legal_notarization"
                targetUserId={String(userId)}
              />
            </Form.Item>
          </div>

          <Divider dashed titlePlacement="start" plain style={{ fontSize: 12, color: '#8c8c8c', margin: '12px 0 16px' }}>
            证件有效期限
          </Divider>
          <Form.Item name="validity_type" label="有效期限">
            <Radio.Group>
              <Radio value="long_term">长期有效</Radio>
              <Radio value="fixed">按证件到期日</Radio>
            </Radio.Group>
          </Form.Item>
          {activeValidityType === 'fixed' && (
            <Form.Item name="expire_at" label="证件到期日期" rules={[{ required: true, message: '请选择证件到期日期' }]}>
              <DatePicker style={{ width: '100%' }} />
            </Form.Item>
          )}

          <Divider dashed titlePlacement="start" plain style={{ fontSize: 12, color: '#8c8c8c', margin: '12px 0 16px' }}>
            认证状态与管理审核
          </Divider>
          <Form.Item name="status" label="认证状态" rules={[{ required: true, message: '请选择认证状态' }]}>
            <Select
              options={[
                { value: 'approved', label: '已通过 (Approved)' },
                { value: 'pending', label: '审核中 (Pending)' },
                { value: 'rejected', label: '已驳回 (Rejected)' },
              ]}
            />
          </Form.Item>
          <Form.Item name="reject_reason" label="驳回原因">
            <Input.TextArea rows={2} placeholder="若审核驳回，请填写具体原因，用户端可见" maxLength={500} />
          </Form.Item>
          <Form.Item name="admin_remark" label="管理员备注">
            <Input.TextArea rows={2} placeholder="仅管理员可见的内部备忘说明" maxLength={500} />
          </Form.Item>
          <Form.Item name="is_default" label="设为默认实名主体" valuePropName="checked">
            <Space align="center">
              <Switch checkedChildren="默认" unCheckedChildren="普通" />
              <Text type="secondary" style={{ fontSize: 12 }}>
                设为默认后，用户端（个人中心、开票等）将默认优先展示此实名信息
              </Text>
            </Space>
          </Form.Item>
        </Form>
      </Modal>

      {/* Quick Reject Modal */}
      <Modal
        title="驳回实名认证"
        open={Boolean(rejectTarget)}
        onCancel={() => setRejectTarget(null)}
        onOk={() => void handleConfirmQuickReject()}
        okText="确认驳回"
        okButtonProps={{ danger: true }}
        cancelText="取消"
        width={isMobile ? 'calc(100vw - 28px)' : 480}
        style={isMobile ? { maxWidth: '100vw', top: 32, margin: '0 auto' } : undefined}
        destroyOnHidden
      >
        <div style={{ marginBottom: 12 }}>
          请填写驳回原因（用户端可见），以便用户核对并修正：
        </div>
        <Input.TextArea
          rows={3}
          value={rejectReason}
          onChange={(e) => setRejectReason(e.target.value)}
          placeholder="例如：证件照片模糊不清，请重新拍摄上传清晰证件面"
          maxLength={300}
        />
      </Modal>
    </div>
  );
};

export default UserKycListManager;
