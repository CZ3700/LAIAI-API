import React, { useState, useMemo, useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import adminI18n from '../../i18n';
import './adminForms.css';
import {
  Modal,
  Table,
  Input,
  Button,
  Tag,
  Space,
  Typography,
  Tooltip,
  Popconfirm,
  Radio,
  Empty,
  Alert,
  message,
  theme,
} from 'antd';
import type { TableColumnsType } from 'antd';
import {
  SearchOutlined,
  PlusOutlined,
  DeleteOutlined,
  EditOutlined,
  CopyOutlined,
  ImportOutlined,
  ClearOutlined,
  CheckOutlined,
  CloseOutlined,
  MailOutlined,
  ReloadOutlined,
} from '@ant-design/icons';

const { Text, Paragraph } = Typography;
const { TextArea } = Input;

type EmailRuleType = 'domain' | 'wildcard_domain' | 'exact_email' | 'invalid';

interface EmailRuleItem {
  id: string;
  raw: string;
  type: EmailRuleType;
  scopeDesc: string;
  isValid: boolean;
}

interface SecurityEmailModalProps {
  open: boolean;
  mode: 'view' | 'edit';
  initialList: string[];
  onClose: () => void;
  onSave?: (newList: string[]) => void;
  onSaveAndApply?: (newList: string[]) => Promise<boolean | void>;
  onSwitchToEdit?: () => void;
}

// 默认推荐常用主流邮箱域名
const DEFAULT_COMMON_EMAIL_DOMAINS = [
  'qq.com',
  '163.com',
  '126.com',
  'foxmail.com',
  'outlook.com',
  'hotmail.com',
  'gmail.com',
  'aliyun.com',
  'icloud.com',
  'yeah.net',
  'sina.com',
  'sohu.com',
];

function isValidDomainName(domain: string): boolean {
  const d = domain.trim().toLowerCase();
  if (!d || d.length > 253 || !d.includes('.')) return false;
  const labels = d.split('.');
  if (labels.length < 2) return false;
  const tld = labels[labels.length - 1];
  if (!tld || tld.length < 2) return false;
  return labels.every(
    (label) =>
      label.length > 0 &&
      label.length <= 63 &&
      /^[a-z0-9-]+$/.test(label) &&
      !label.startsWith('-') &&
      !label.endsWith('-')
  );
}

function normalizeEmailRuleInput(rawStr: string, extractDomainOnly = false): string {
  const trimmed = rawStr.trim().toLowerCase();
  if (!trimmed) return '';
  if (trimmed.startsWith('@')) {
    return trimmed.slice(1).trim();
  }
  if (extractDomainOnly && trimmed.includes('@')) {
    const parts = trimmed.split('@');
    const domainPart = parts[parts.length - 1]?.trim() || '';
    return domainPart;
  }
  return trimmed;
}

function parseEmailRule(rawStr: string, index: number): EmailRuleItem {
  const trimmed = rawStr.trim();
  const id = `${index}-${trimmed}`;

  if (!trimmed) {
    return { id, raw: '', type: 'invalid', scopeDesc: adminI18n.t('ui_admin.rules_empty_value'), isValid: false };
  }

  // 检测 @domain.com 形式
  if (trimmed.startsWith('@')) {
    const domainPart = trimmed.slice(1).trim();
    if (isValidDomainName(domainPart)) {
      return {
        id,
        raw: trimmed,
        type: 'domain',
        scopeDesc: adminI18n.t('ui_admin.rules_email_scope', { v0: domainPart.toLowerCase() }),
        isValid: true,
      };
    }
    return {
      id,
      raw: trimmed,
      type: 'invalid',
      scopeDesc: adminI18n.t('ui_admin.rules_invalid_domain'),
      isValid: false,
    };
  }

  // 检测 *.domain.com 通配子域名形式
  if (trimmed.startsWith('*.')) {
    const domainPart = trimmed.slice(2).trim();
    if (isValidDomainName(domainPart)) {
      return {
        id,
        raw: trimmed,
        type: 'wildcard_domain',
        scopeDesc: adminI18n.t('ui_admin.rules_wildcard_scope', { v0: domainPart.toLowerCase() }),
        isValid: true,
      };
    }
    return {
      id,
      raw: trimmed,
      type: 'invalid',
      scopeDesc: adminI18n.t('ui_admin.rules_invalid_wildcard'),
      isValid: false,
    };
  }

  // 检测完整邮箱地址 user@domain.com
  if (trimmed.includes('@')) {
    const parts = trimmed.split('@');
    if (parts.length === 2) {
      const [local, domainPart] = parts;
      if (local.includes('+')) {
        return {
          id,
          raw: trimmed,
          type: 'invalid',
          scopeDesc: adminI18n.t('ui_admin.rules_plus_alias'),
          isValid: false,
        };
      }
      if (
        local.length > 0 &&
        local.length <= 64 &&
        !/\s/.test(local) &&
        !local.startsWith('.') &&
        !local.endsWith('.') &&
        !local.includes('..') &&
        isValidDomainName(domainPart)
      ) {
        return {
          id,
          raw: trimmed,
          type: 'exact_email',
          scopeDesc: adminI18n.t('ui_admin.rules_exact_scope', { v0: domainPart.toLowerCase() }),
          isValid: true,
        };
      }
    }
    return {
      id,
      raw: trimmed,
      type: 'invalid',
      scopeDesc: adminI18n.t('ui_admin.rules_invalid_email'),
      isValid: false,
    };
  }

  // 检测标准域名 qq.com
  if (isValidDomainName(trimmed)) {
    return {
      id,
      raw: trimmed,
      type: 'domain',
      scopeDesc: adminI18n.t('ui_admin.rules_email_scope', { v0: trimmed.toLowerCase() }),
      isValid: true,
    };
  }

  return {
    id,
    raw: trimmed,
    type: 'invalid',
    scopeDesc: adminI18n.t('ui_admin.rules_invalid_rule'),
    isValid: false,
  };
}

export const SecurityEmailModal: React.FC<SecurityEmailModalProps> = ({
  open,
  mode,
  initialList,
  onClose,
  onSave,
  onSaveAndApply,
  onSwitchToEdit,
}) => {
  const { token } = theme.useToken();
  const { t, i18n } = useTranslation();

  // 当前正在编辑的列表数据
  const [rules, setRules] = useState<string[]>([]);
  // 搜索关键字
  const [searchText, setSearchText] = useState('');
  // 分类过滤
  const [typeFilter, setTypeFilter] = useState<string>('all');
  // 批量选中的 keys
  const [selectedRowKeys, setSelectedRowKeys] = useState<React.Key[]>([]);

  // 单条录入输入框状态
  const [singleInput, setSingleInput] = useState('');
  const [singleInputError, setSingleInputError] = useState<string | null>(null);

  // 行内编辑状态
  const [editingId, setEditingId] = useState<string | null>(null);
  const [editingText, setEditingText] = useState('');

  // 批量导入子对话框状态
  const [importModalOpen, setImportModalOpen] = useState(false);
  const [importText, setImportText] = useState('');
  const [importMode, setImportMode] = useState<'append' | 'overwrite'>('append');
  const [importParseMode, setImportParseMode] = useState<'keep' | 'extract_domain'>('keep');

  // 保存中状态（区分「保存更新」与「保存更新关闭」按钮 loading）
  const [savingMode, setSavingMode] = useState<'keep' | 'close' | null>(null);
  const saving = savingMode !== null;
  // 分页状态（用于跨页连续显示序号 #）
  const [currentPage, setCurrentPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);

  // 初始化列表（仅在弹窗打开时初始化，避免父组件每秒时钟刷新传入新数组引用导致输入被清空）
  useEffect(() => {
    if (open) {
      setRules([...initialList]);
      setSearchText('');
      setTypeFilter('all');
      setSelectedRowKeys([]);
      setSingleInput('');
      setSingleInputError(null);
      setEditingId(null);
      setCurrentPage(1);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // 解析所有的规则条目
  const parsedItems: EmailRuleItem[] = useMemo(() => {
    return rules.map((r, i) => parseEmailRule(r, i));
  }, [rules, i18n.resolvedLanguage]);

  // 筛选后的展示列表
  const filteredItems = useMemo(() => {
    return parsedItems.filter((item) => {
      if (searchText.trim()) {
        const query = searchText.trim().toLowerCase();
        if (!item.raw.toLowerCase().includes(query)) {
          return false;
        }
      }
      if (typeFilter === 'domain' && item.type !== 'domain') return false;
      if (typeFilter === 'wildcard_domain' && item.type !== 'wildcard_domain') return false;
      if (typeFilter === 'exact_email' && item.type !== 'exact_email') return false;
      if (typeFilter === 'invalid' && item.isValid) return false;
      return true;
    });
  }, [parsedItems, searchText, typeFilter]);

  // 统计概览
  const stats = useMemo(() => {
    let domainCount = 0;
    let wildcardCount = 0;
    let emailCount = 0;
    let invalidCount = 0;
    for (const item of parsedItems) {
      if (!item.isValid) {
        invalidCount++;
      } else if (item.type === 'domain') {
        domainCount++;
      } else if (item.type === 'wildcard_domain') {
        wildcardCount++;
      } else if (item.type === 'exact_email') {
        emailCount++;
      }
    }
    return { total: parsedItems.length, domainCount, wildcardCount, emailCount, invalidCount };
  }, [parsedItems]);

  // 单条添加规则
  const handleAddSingle = () => {
    const val = normalizeEmailRuleInput(singleInput);
    if (!val) {
      setSingleInputError('ui_admin.rules_email_required');
      return;
    }
    if (rules.some((r) => normalizeEmailRuleInput(r) === val.toLowerCase())) {
      setSingleInputError('ui_admin.rules_duplicate');
      return;
    }
    const testItem = parseEmailRule(val, 0);
    if (!testItem.isValid) {
      setSingleInputError(val.includes('+') ? 'ui_admin.rules_no_alias' : 'ui_admin.rules_email_format');
      return;
    }

    setRules([val, ...rules]);
    setSingleInput('');
    setSingleInputError(null);
    message.success(t('ui_admin.rules_added', { v0: val }));
  };

  // 快捷填入常用主流邮箱域名
  const handleApplyCommonDomains = () => {
    const existingLower = new Set(rules.map((r) => r.toLowerCase()));
    const toAdd = DEFAULT_COMMON_EMAIL_DOMAINS.filter((d) => !existingLower.has(d));
    if (toAdd.length === 0) {
      message.info(t('ui_admin.rules_domains_present'));
      return;
    }
    setRules([...rules, ...toAdd]);
    message.success(t('ui_admin.rules_domains_added', { v0: toAdd.length }));
  };

  // 一键复制全部
  const handleCopyAll = () => {
    if (rules.length === 0) {
      message.info(t('ui_admin.rules_empty'));
      return;
    }
    const content = rules.join('\n');
    navigator.clipboard
      .writeText(content)
      .then(() => {
        message.success(t('ui_admin.rules_copied', { v0: rules.length }));
      })
      .catch(() => {
        message.error(t('tokens.copy_failed'));
      });
  };

  // 单项删除
  const handleDeleteRow = (raw: string) => {
    const next = rules.filter((r) => r !== raw);
    setRules(next);
    setSelectedRowKeys(selectedRowKeys.filter((k) => !String(k).endsWith(`-${raw}`)));
    message.success(t('ui_admin.rules_removed'));
  };

  // 批量删除选中的项
  const handleBatchDelete = () => {
    if (selectedRowKeys.length === 0) return;
    const selectedRaws = new Set(
      filteredItems.filter((item) => selectedRowKeys.includes(item.id)).map((item) => item.raw)
    );
    const next = rules.filter((r) => !selectedRaws.has(r));
    setRules(next);
    setSelectedRowKeys([]);
    message.success(t('ui_admin.rules_selected_removed', { v0: selectedRaws.size }));
  };

  // 清空全部
  const handleClearAll = () => {
    setRules([]);
    setSelectedRowKeys([]);
    message.success(t('ui_admin.rules_cleared'));
  };

  // 保存行内编辑
  const handleSaveEdit = (oldRaw: string) => {
    const val = normalizeEmailRuleInput(editingText);
    if (!val) {
      message.error(t('ui_admin.rules_domain_required'));
      return;
    }
    const testItem = parseEmailRule(val, 0);
    if (!testItem.isValid) {
      message.error(
        val.includes('+')
          ? t('ui_admin.rules_no_alias')
          : t('ui_admin.rules_email_format')
      );
      return;
    }
    if (
      val.toLowerCase() !== normalizeEmailRuleInput(oldRaw) &&
      rules.some((r) => normalizeEmailRuleInput(r) === val.toLowerCase())
    ) {
      message.error(t('ui_admin.rules_duplicate'));
      return;
    }
    const idx = rules.indexOf(oldRaw);
    if (idx !== -1) {
      const next = [...rules];
      next[idx] = val;
      setRules(next);
      setEditingId(null);
      setEditingText('');
      message.success(t('ui_admin.rules_updated'));
    }
  };

  // 批量解析导入
  const handleConfirmImport = () => {
    if (!importText.trim()) {
      message.warning(t('ui_admin.rules_import_required'));
      return;
    }
    const extractOnly = importParseMode === 'extract_domain';
    const rawTokens = importText
      .split(/[\r\n,;，；\s]+/)
      .map((s) => normalizeEmailRuleInput(s, extractOnly))
      .filter(Boolean);

    if (rawTokens.length === 0) {
      message.warning(t('ui_admin.rules_none_valid'));
      return;
    }

    const validTokens: string[] = [];
    let invalidCount = 0;
    for (const tokenStr of rawTokens) {
      if (parseEmailRule(tokenStr, 0).isValid) {
        validTokens.push(tokenStr);
      } else {
        invalidCount++;
      }
    }

    if (validTokens.length === 0) {
      message.error(t('ui_admin.rules_bad_domains', { v0: invalidCount }));
      return;
    }

    if (importMode === 'overwrite') {
      const seen = new Set<string>();
      const unique: string[] = [];
      for (const tokenStr of validTokens) {
        const lower = tokenStr.toLowerCase();
        if (!seen.has(lower)) {
          seen.add(lower);
          unique.push(tokenStr);
        }
      }
      setRules(unique);
      setCurrentPage(1);
      message.success(
        t('ui_admin.rules_replaced', { v0: unique.length, v1: invalidCount > 0 ? t('ui_admin.rules_skipped', { v0: invalidCount }) : '' })
      );
    } else {
      const seen = new Set(rules.map((r) => normalizeEmailRuleInput(r)));
      const next = [...rules];
      let added = 0;
      for (const tokenStr of validTokens) {
        const lower = tokenStr.toLowerCase();
        if (!seen.has(lower)) {
          seen.add(lower);
          next.push(tokenStr);
          added++;
        }
      }
      setRules(next);
      message.success(
        t('ui_admin.rules_appended', { v0: added, v1: invalidCount > 0 ? t('ui_admin.rules_skipped', { v0: invalidCount }) : '' })
      );
    }

    setImportModalOpen(false);
    setImportText('');
  };

  // 若输入框还有未点击“+ 添加规则”的内容，保存前自动校验并并入列表
  const resolveRulesBeforeSave = (): string[] | null => {
    let candidateRules = rules;
    const val = normalizeEmailRuleInput(singleInput);
    if (val) {
      const testItem = parseEmailRule(val, 0);
      if (!testItem.isValid) {
        setSingleInputError(val.includes('+') ? 'ui_admin.rules_no_alias' : 'ui_admin.rules_email_format');
        return null;
      }
      if (!rules.some((r) => normalizeEmailRuleInput(r) === val.toLowerCase())) {
        candidateRules = [val, ...rules];
      }
      setRules(candidateRules);
      setSingleInput('');
      setSingleInputError(null);
    }
    const invalidItem = candidateRules.find((r, i) => !parseEmailRule(r, i).isValid);
    if (invalidItem) {
      message.error(t('ui_admin.rules_fix_rule', { v0: invalidItem }));
      return null;
    }
    return candidateRules;
  };

  // 直接保存写入数据库并立即生效（closeAfterSave 控制保存后是否关闭当前弹窗）
  const handlePersistSave = async (closeAfterSave: boolean) => {
    const finalRules = resolveRulesBeforeSave();
    if (!finalRules) return;
    if (!onSaveAndApply) {
      if (onSave) {
        onSave(finalRules);
      }
      if (closeAfterSave) {
        onClose();
      }
      return;
    }
    setSavingMode(closeAfterSave ? 'close' : 'keep');
    try {
      if (onSave) {
        onSave(finalRules);
      }
      const res = await onSaveAndApply(finalRules);
      if (res !== false && closeAfterSave) {
        onClose();
      }
    } catch {
      // 错误由请求全局拦截器弹出
    } finally {
      setSavingMode(null);
    }
  };

  // 渲染类型 Tag
  const renderTypeTag = (itemType: EmailRuleType, isValid: boolean) => {
    if (!isValid || itemType === 'invalid') {
      return <Tag color="error">{t('ui_admin.rules_invalid')}</Tag>;
    }
    switch (itemType) {
      case 'domain':
        return <Tag color="processing">{t('ui_admin.rules_email_domain')}</Tag>;
      case 'wildcard_domain':
        return <Tag color="cyan">{t('ui_admin.rules_wildcard')}</Tag>;
      case 'exact_email':
        return <Tag color="purple">{t('ui_admin.rules_exact')}</Tag>;
      default:
        return <Tag>{t('assets.unknown')}</Tag>;
    }
  };

  // 表格列定义
  const columns: TableColumnsType<EmailRuleItem> = [
    {
      title: '#',
      dataIndex: 'id',
      key: 'index',
      width: 60,
      align: 'center',
      render: (_: any, __: any, index: number) => (
        <Text type="secondary" style={{ fontSize: 12 }}>
          {(currentPage - 1) * pageSize + index + 1}
        </Text>
      ),
    },
    {
      title: t('ui_admin.rules_allowed_address'),
      dataIndex: 'raw',
      key: 'raw',
      render: (raw: string, record: EmailRuleItem) => {
        if (mode === 'edit' && editingId === record.id) {
          return (
            <Space size={4}>
              <Input
                size="small"
                aria-label={t('ui_admin.rules_edit')}
                value={editingText}
                onChange={(e) => setEditingText(e.target.value)}
                onPressEnter={() => handleSaveEdit(raw)}
                style={{ width: 240 }}
                autoFocus
              />
              <Tooltip title={t('ui_admin.rules_save_changes')}>
                <Button
                  aria-label={t('ui_admin.rules_save_changes')}
                  size="small"
                  type="text"
                  icon={<CheckOutlined style={{ color: token.colorSuccess }} />}
                  onClick={() => handleSaveEdit(raw)}
                />
              </Tooltip>
              <Tooltip title={t('common.cancel')}>
                <Button
                  aria-label={t('common.cancel')}
                  size="small"
                  type="text"
                  icon={<CloseOutlined />}
                  onClick={() => {
                    setEditingId(null);
                    setEditingText('');
                  }}
                />
              </Tooltip>
            </Space>
          );
        }

        return (
          <Space size={6}>
            <Text code copyable={{ text: raw }} style={{ fontSize: 13, fontWeight: 500 }}>
              {raw}
            </Text>
          </Space>
        );
      },
    },
    {
      title: t('ui_admin.rules_rule_type'),
      dataIndex: 'type',
      key: 'type',
      width: 120,
      render: (_: any, record: EmailRuleItem) => renderTypeTag(record.type, record.isValid),
    },
    {
      title: t('ui_admin.rules_scope'),
      dataIndex: 'scopeDesc',
      key: 'scopeDesc',
      width: 240,
      render: (scopeDesc: string, record: EmailRuleItem) => (
        <Text type={record.isValid ? 'secondary' : 'danger'} style={{ fontSize: 12 }}>
          {scopeDesc}
        </Text>
      ),
    },
    ...(mode === 'edit'
      ? [
          {
            title: t('common.actions'),
            key: 'action',
            width: 100,
            align: 'center' as const,
            render: (_: any, record: EmailRuleItem) => (
              <Space size={4}>
                <Tooltip title={t('ui_admin.rules_edit')}>
                  <Button
                    aria-label={t('ui_admin.rules_edit')}
                    type="text"
                    size="small"
                    icon={<EditOutlined />}
                    onClick={() => {
                      setEditingId(record.id);
                      setEditingText(record.raw);
                    }}
                  />
                </Tooltip>
                <Tooltip title={t('common.delete')}>
                  <Popconfirm
                    title={t('ui_admin.rules_remove')}
                    okText={t('common.delete')}
                    cancelText={t('common.cancel')}
                    okButtonProps={{ danger: true }}
                    onConfirm={() => handleDeleteRow(record.raw)}
                  >
                    <Button aria-label={t('common.delete')} type="text" size="small" danger icon={<DeleteOutlined />} />
                  </Popconfirm>
                </Tooltip>
              </Space>
            ),
          },
        ]
      : []),
  ];

  return (
    <>
      <Modal
        className="admin-dialog admin-rules"
        open={open}
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 10, paddingBottom: 4 }}>
            <MailOutlined
              style={{
                fontSize: 20,
                color: token.colorPrimary,
              }}
            />
            <div>
              <div style={{ fontSize: 16, fontWeight: 600 }}>
                {mode === 'view' ? t('ui_admin.rules_email_view') : t('ui_admin.rules_email_edit')}
              </div>
              <Text type="secondary" style={{ fontSize: 12, fontWeight: 'normal' }}>
                {t('ui_admin.rules_email_help')}
              </Text>
            </div>
          </div>
        }
        width={880}
        onCancel={onClose}
        styles={{
          body: {
            padding: '16px 20px 8px',
            maxHeight: 'calc(85vh - 120px)',
            overflowY: 'auto',
          },
        }}
        footer={
          <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', width: '100%', flexWrap: 'wrap', gap: 8 }}>
            <div>
              <Text type="secondary" style={{ fontSize: 12 }}>
                {t('ui_admin.rules_total', { v0: rules.length })}
                {stats.invalidCount > 0 && (
                  <Text type="danger" style={{ marginLeft: 8 }}>
                    {t('ui_admin.rules_invalid_count', { v0: stats.invalidCount })}
                  </Text>
                )}
              </Text>
            </div>
            <Space wrap>
              {mode === 'view' ? (
                <>
                  <Button icon={<CopyOutlined />} onClick={handleCopyAll}>
                    {t('ui_admin.rules_copy_all')}
                  </Button>
                  {onSwitchToEdit && (
                    <Button type="primary" icon={<EditOutlined />} onClick={onSwitchToEdit}>
                      {t('ui_admin.rules_switch_edit')}
                    </Button>
                  )}
                  <Button onClick={onClose}>{t('common.close')}</Button>
                </>
              ) : (
                <>
                  <Button onClick={onClose} disabled={saving}>
                    {t('common.cancel')}
                  </Button>
                  <Button
                    loading={savingMode === 'keep'}
                    disabled={saving}
                    onClick={() => handlePersistSave(false)}
                  >
                    {t('ui_admin.rules_save')}
                  </Button>
                  <Button
                    type="primary"
                    loading={savingMode === 'close'}
                    disabled={saving}
                    onClick={() => handlePersistSave(true)}
                  >
                    {t('ui_admin.rules_save_close')}
                  </Button>
                </>
              )}
            </Space>
          </div>
        }
      >
        <Space orientation="vertical" size="middle" style={{ width: '100%' }}>
          {/* 编辑模式下的单条快速录入条 */}
          {mode === 'edit' && (
            <div
              style={{
                padding: '12px 14px',
                background: token.colorFillAlter,
                border: `1px solid ${token.colorBorderSecondary}`,
                borderRadius: 8,
              }}
            >
              <div className="admin-rule-input">
                <div style={{ flex: 1 }}>
                  <Input
                    aria-label={t('ui_admin.rules_email_hint')}
                    placeholder={t('ui_admin.rules_email_hint')}
                    value={singleInput}
                    status={singleInputError ? 'error' : ''}
                    onChange={(e) => {
                      setSingleInput(e.target.value);
                      if (singleInputError) setSingleInputError(null);
                    }}
                    onPressEnter={handleAddSingle}
                    allowClear
                  />
                  {singleInputError && (
                    <div style={{ marginTop: 4 }}>
                      <Text type="danger" style={{ fontSize: 12 }}>
                        {t(singleInputError)}
                      </Text>
                    </div>
                  )}
                </div>
                <Button type="primary" icon={<PlusOutlined />} onClick={handleAddSingle}>
                  {t('ui_admin.rules_add')}
                </Button>
              </div>
            </div>
          )}

          {/* 工具栏与过滤栏 */}
          <div
            style={{
              display: 'flex',
              justifyContent: 'space-between',
              alignItems: 'center',
              flexWrap: 'wrap',
              gap: 8,
            }}
          >
            {/* 左侧搜索与分类过滤 */}
            <Space size="middle" wrap>
              <Input
                aria-label={t('ui_admin.rules_search_email')}
                    placeholder={t('ui_admin.rules_search_email')}
                prefix={<SearchOutlined style={{ color: token.colorTextSecondary }} />}
                value={searchText}
                onChange={(e) => setSearchText(e.target.value)}
                allowClear
                style={{ width: 200 }}
              />
              <Radio.Group
                size="small"
                value={typeFilter}
                onChange={(e) => setTypeFilter(e.target.value)}
                optionType="button"
                buttonStyle="solid"
              >
                <Radio.Button value="all">{t('common.all')} ({stats.total})</Radio.Button>
                <Radio.Button value="domain">{t('ui_admin.rules_email_domain')} ({stats.domainCount})</Radio.Button>
                {stats.wildcardCount > 0 && (
                  <Radio.Button value="wildcard_domain">{t('ui_admin.rules_wildcard')} ({stats.wildcardCount})</Radio.Button>
                )}
                <Radio.Button value="exact_email">{t('ui_admin.rules_exact')} ({stats.emailCount})</Radio.Button>
                {stats.invalidCount > 0 && (
                  <Radio.Button value="invalid">{t('ui_admin.rules_invalid')} ({stats.invalidCount})</Radio.Button>
                )}
              </Radio.Group>
            </Space>

            {/* 右侧批量与功能按钮 */}
            <Space size="small" wrap>
              {selectedRowKeys.length > 0 && mode === 'edit' && (
                <Popconfirm
                  title={t('ui_admin.rules_delete_selected', { v0: selectedRowKeys.length })}
                  onConfirm={handleBatchDelete}
                  okText={t('common.delete')}
                  cancelText={t('common.cancel')}
                  okButtonProps={{ danger: true }}
                >
                  <Button danger size="small" icon={<DeleteOutlined />}>
                    {t('ui_admin.rules_bulk_delete', { v0: selectedRowKeys.length })}
                  </Button>
                </Popconfirm>
              )}

              {mode === 'edit' && (
                <>
                  <Button
                    size="small"
                    icon={<ImportOutlined />}
                    onClick={() => setImportModalOpen(true)}
                  >
                    {t('ui_admin.rules_bulk_import')}
                  </Button>
                  <Tooltip title={t('ui_admin.rules_common_help')}>
                    <Button size="small" icon={<ReloadOutlined />} onClick={handleApplyCommonDomains}>
                      {t('ui_admin.rules_common_domains')}
                    </Button>
                  </Tooltip>
                  {rules.length > 0 && (
                    <Popconfirm
                      title={t('ui_admin.rules_clear_question')}
                      onConfirm={handleClearAll}
                      okText={t('ui_admin.rules_clear_confirm')}
                      cancelText={t('common.cancel')}
                      okButtonProps={{ danger: true }}
                    >
                      <Button size="small" danger icon={<ClearOutlined />}>
                        {t('common.clear')}
                      </Button>
                    </Popconfirm>
                  )}
                </>
              )}

              <Button size="small" icon={<CopyOutlined />} onClick={handleCopyAll}>
                {t('ui_admin.rules_copy_all')}
              </Button>
            </Space>
          </div>

          {/* 表格区 */}
          <Table
            size="small"
            rowKey="id"
            columns={columns}
            scroll={{ x: 760 }}
            dataSource={filteredItems}
            rowSelection={
              mode === 'edit'
                ? {
                    selectedRowKeys,
                    onChange: (keys) => setSelectedRowKeys(keys),
                  }
                : undefined
            }
            pagination={{
              current: currentPage,
              pageSize,
              pageSizeOptions: ['10', '20', '50', '100', '200'],
              showSizeChanger: true,
              showQuickJumper: true,
              showTotal: (total) => t('ui_admin.rules_total', { v0: total }),
              onChange: (page, size) => {
                setCurrentPage(page);
                setPageSize(size);
              },
            }}
            locale={{
              emptyText: (
                <Empty
                  image={Empty.PRESENTED_IMAGE_SIMPLE}
                  description={
                    searchText ? (
                      <span>{t('ui_admin.rules_no_match', { v0: searchText })}</span>
                    ) : (
                      <span>{t('ui_admin.rules_email_empty')}</span>
                    )
                  }
                />
              ),
            }}
          />
        </Space>
      </Modal>

      {/* 批量导入子对话框 */}
      <Modal
        className="admin-dialog admin-rules"
        open={importModalOpen}
        title={
          <div style={{ display: 'flex', alignItems: 'center', gap: 8 }}>
            <ImportOutlined style={{ color: token.colorPrimary }} />
            <span>{t('ui_admin.rules_email_import')}</span>
          </div>
        }
        width={640}
        onCancel={() => {
          setImportModalOpen(false);
          setImportText('');
        }}
        onOk={handleConfirmImport}
        okText={t('ui_admin.rules_import')}
        cancelText={t('common.cancel')}
      >
        <Space orientation="vertical" size="small" style={{ width: '100%' }}>
          <Alert
            type="info"
            showIcon
            message={t('ui_admin.rules_separators')}
          />
          <div style={{ margin: '8px 0 4px' }}>
            <Text strong>{t('ui_admin.rules_method')}</Text>
            <Radio.Group
              style={{ marginLeft: 10 }}
              value={importMode}
              onChange={(e) => setImportMode(e.target.value)}
            >
              <Radio value="append">{t('ui_admin.rules_append')}</Radio>
              <Radio value="overwrite">{t('ui_admin.rules_replace')}</Radio>
            </Radio.Group>
          </div>
          <div style={{ margin: '4px 0 6px' }}>
            <Text strong>{t('ui_admin.rules_parse_mode')}</Text>
            <Radio.Group
              style={{ marginLeft: 10 }}
              value={importParseMode}
              onChange={(e) => setImportParseMode(e.target.value)}
            >
              <Radio value="keep">{t('ui_admin.rules_preserve')}</Radio>
              <Radio value="extract_domain">{t('ui_admin.rules_domain_only')}</Radio>
            </Radio.Group>
          </div>
          <TextArea
            rows={10}
            placeholder={`${t('ui_admin.rules_example')}\nqq.com\n163.com\n@gmail.com\n*.edu.cn\nvip_user@company.com`}
            value={importText}
            onChange={(e) => setImportText(e.target.value)}
            style={{ fontFamily: 'monospace', fontSize: 13 }}
          />
          <Paragraph type="secondary" style={{ fontSize: 12, margin: 0 }}>
            {t('ui_admin.rules_normalize')}
          </Paragraph>
        </Space>
      </Modal>
    </>
  );
};
