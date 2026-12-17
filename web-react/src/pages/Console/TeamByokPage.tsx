import React, { useEffect, useMemo, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Divider,
  Form,
  Grid,
  Input,
  InputNumber,
  List,
  Modal,
  Popconfirm,
  Select,
  Space,
  Switch,
  Table,
  Tabs,
  Tag,
  Typography,
  message,
} from 'antd';
import {
  BellOutlined,
  CheckOutlined,
  CloseOutlined,
  CloudOutlined,
  CopyOutlined,
  DeleteOutlined,
  LoginOutlined,
  PlusOutlined,
  ReloadOutlined,
  SettingOutlined,
  SwapOutlined,
  TeamOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import request, { coreApi } from '../../utils/request';
import useAuthStore from '../../store/auth';
import { copyToClipboard } from '../../utils/clipboard';
import { UNIFIED_ROLE_META, normalizeUnifiedRole } from '../../utils/roles';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';

export const TeamByokPage: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const { user, setUser, setToken } = useAuthStore();
  const [loading, setLoading] = useState(true);
  const [orgs, setOrgs] = useState<any[]>([]);
  const [members, setMembers] = useState<any[]>([]);
  const [invitations, setInvitations] = useState<any[]>([]);
  const [publicTeams, setPublicTeams] = useState<any[]>([]);
  const [byoks, setByoks] = useState<any[]>([]);
  const [joinSettings, setJoinSettings] = useState<any>(null);
  const [savingJoin, setSavingJoin] = useState(false);

  const [orgModalOpen, setOrgModalOpen] = useState(false);
  const [joinModalOpen, setJoinModalOpen] = useState(false);
  const [joining, setJoining] = useState(false);
  const [memberModalOpen, setMemberModalOpen] = useState(false);
  const [byokModalOpen, setByokModalOpen] = useState(false);

  const [orgForm] = Form.useForm();
  const [joinForm] = Form.useForm();
  const [joinSettingsForm] = Form.useForm();
  const [memberForm] = Form.useForm();
  const [byokForm] = Form.useForm();
  const [alertForm] = Form.useForm();

  const currentOrg = useMemo(
    () => orgs.find((o) => Number(o.org_id ?? o.id) === Number(user?.org_id)) || null,
    [orgs, user?.org_id],
  );
  const myOrgRole = normalizeUnifiedRole(currentOrg?.role);
  const canManageOrg = myOrgRole === 'superadmin' || myOrgRole === 'admin';
  const isTeamOrg = Number(currentOrg?.kind) === 1;

  const loadAll = async () => {
    setLoading(true);
    try {
      const [oRes, mRes, iRes, pRes, jRes, bRes, aRes] = await Promise.all([
        coreApi.get('/orgs').catch(() => ({ orgs: [] })),
        coreApi.get('/org/members').catch(() => ({ members: [] })),
        coreApi.get('/invitations').catch(() => ({ invitations: [] })),
        coreApi.get('/orgs/public').catch(() => ({ orgs: [] })),
        coreApi.get('/org/join-settings').catch(() => null),
        coreApi.get('/org/byok-channels').catch(() => ({ channels: [] })),
        coreApi.get('/org/balance-alert').catch(() => ({})),
      ]);
      setOrgs(Array.isArray((oRes as any)?.orgs) ? (oRes as any).orgs : Array.isArray(oRes) ? oRes : []);
      setMembers(Array.isArray((mRes as any)?.members) ? (mRes as any).members : Array.isArray(mRes) ? mRes : []);
      setInvitations(Array.isArray((iRes as any)?.invitations) ? (iRes as any).invitations : []);
      setPublicTeams(Array.isArray((pRes as any)?.orgs) ? (pRes as any).orgs : []);
      setJoinSettings(jRes || null);
      if (jRes) {
        joinSettingsForm.setFieldsValue({
          allow_join: Boolean((jRes as any).allow_join),
          join_public: Boolean((jRes as any).join_public),
          join_default_role: (jRes as any).join_default_role || 'user',
        });
      }
      setByoks(Array.isArray((bRes as any)?.channels) ? (bRes as any).channels : Array.isArray(bRes) ? bRes : []);
      alertForm.setFieldsValue(aRes || {});
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadAll();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [user?.org_id]);

  const handleSwitchOrg = async (orgId: number) => {
    if (!orgId || orgId === Number(user?.org_id)) return;
    const res: any = await coreApi.post('/auth/switch', { org_id: orgId });
    const nextTok = res?.token || res?.access_token;
    if (nextTok) {
      setToken(nextTok);
    }
    const boot: any = await request.get('/console/bootstrap').catch(() => null);
    if (boot?.user) {
      setUser(boot.user);
    }
    message.success(t('team.org_switched', '已切换当前组织'));
  };

  const onCreateOrg = async () => {
    const vals = await orgForm.validateFields();
    await coreApi.post('/orgs', { name: vals.name.trim() });
    message.success(t('team.org_created', '团队组织已创建'));
    setOrgModalOpen(false);
    orgForm.resetFields();
    await loadAll();
  };

  const onJoinByCode = async () => {
    const vals = await joinForm.validateFields();
    setJoining(true);
    try {
      const res: any = await coreApi.post('/orgs/join', { join_code: String(vals.join_code || '').trim() });
      message.success(`已加入团队 ${res?.name || ''}（角色：${res?.role || 'user'}）`);
      setJoinModalOpen(false);
      joinForm.resetFields();
      await loadAll();
    } finally {
      setJoining(false);
    }
  };

  const onJoinPublicTeam = async (orgId: number) => {
    setJoining(true);
    try {
      const res: any = await coreApi.post('/orgs/join', { org_id: orgId });
      message.success(`已加入团队 ${res?.name || ''}（角色：${res?.role || 'user'}）`);
      setJoinModalOpen(false);
      await loadAll();
    } finally {
      setJoining(false);
    }
  };

  const onSaveJoinSettings = async (regenerateCode = false) => {
    const vals = await joinSettingsForm.validateFields();
    setSavingJoin(true);
    try {
      const res: any = await coreApi.put('/org/join-settings', {
        allow_join: Boolean(vals.allow_join),
        join_public: Boolean(vals.allow_join && vals.join_public),
        join_default_role: vals.join_default_role || 'user',
        regenerate_code: regenerateCode,
      });
      setJoinSettings(res);
      joinSettingsForm.setFieldsValue({
        allow_join: Boolean(res?.allow_join),
        join_public: Boolean(res?.join_public),
        join_default_role: res?.join_default_role || 'user',
      });
      message.success(regenerateCode ? '已重新生成团队加入码' : '团队加入设置已保存');
    } finally {
      setSavingJoin(false);
    }
  };

  const onAddMember = async () => {
    const vals = await memberForm.validateFields();
    await coreApi.post('/org/members', { email: vals.email.trim(), role: vals.role });
    message.success(t('team.member_invited', '成员邀请已发送，等待对方确认'));
    setMemberModalOpen(false);
    memberForm.resetFields();
    await loadAll();
  };

  const onCreateByok = async () => {
    const vals = await byokForm.validateFields();
    const rawModels = String(vals.models || '').trim();
    const modelList = rawModels
      ? rawModels
          .split(',')
          .map((m) => m.trim())
          .filter(Boolean)
      : [];
    await coreApi.post('/org/byok-channels', {
      name: vals.name.trim(),
      provider: vals.provider,
      base_url: vals.base_url.trim(),
      api_key: vals.api_key.trim(),
      models: modelList,
    });
    message.success(t('team.byok_created', 'BYOK 私有渠道已添加'));
    setByokModalOpen(false);
    byokForm.resetFields();
    await loadAll();
  };

  const onSaveAlert = async () => {
    const vals = await alertForm.validateFields();
    await coreApi.put('/org/balance-alert', {
      low_balance_alert_usd: String(vals.low_balance_alert_usd ?? '0'),
    });
    message.success(t('common.saved', '余额预警配置已保存'));
  };

  const inviteRoleOptions = [
    { value: 'user', label: UNIFIED_ROLE_META.user.orgLabel },
    { value: 'support', label: UNIFIED_ROLE_META.support.orgLabel },
    ...(myOrgRole === 'superadmin' ? [{ value: 'admin', label: UNIFIED_ROLE_META.admin.orgLabel }] : []),
  ];

  const myOrgIds = useMemo(() => new Set(orgs.map((o) => Number(o.org_id ?? o.id))), [orgs]);

  return (
    <Space direction="vertical" size={16} style={{ width: '100%' }}>
      {invitations.length > 0 && (
        <Alert
          type="info"
          showIcon
          title={`您有 ${invitations.length} 条待确认的团队邀请`}
          description={
            <List
              size="small"
              dataSource={invitations}
              renderItem={(inv: any) => {
                const roleMeta = UNIFIED_ROLE_META[normalizeUnifiedRole(inv.role)];
                return (
                  <List.Item
                    style={isMobile ? { flexDirection: 'column', alignItems: 'flex-start', gap: 8 } : undefined}
                    actions={[
                      <Button
                        key="accept"
                        type="primary"
                        size="small"
                        icon={<CheckOutlined />}
                        onClick={async () => {
                          await coreApi.post(`/invitations/${inv.id}/accept`);
                          message.success(`已加入团队 ${inv.org_name}`);
                          await loadAll();
                        }}
                      >
                        接受加入
                      </Button>,
                      <Button
                        key="decline"
                        size="small"
                        danger
                        icon={<CloseOutlined />}
                        onClick={async () => {
                          await coreApi.post(`/invitations/${inv.id}/decline`);
                          message.info('已拒绝邀请');
                          await loadAll();
                        }}
                      >
                        拒绝
                      </Button>,
                    ]}
                  >
                    <Space wrap>
                      <Typography.Text strong>{inv.org_name}</Typography.Text>
                      <Tag color={roleMeta.color}>{roleMeta.orgLabel}</Tag>
                      <Typography.Text type="secondary">邀请人：{inv.inviter_email}</Typography.Text>
                    </Space>
                  </List.Item>
                );
              }}
            />
          }
        />
      )}

      <Card
        title={
          <Space wrap>
            <TeamOutlined />
            <span>{t('menu.team', '团队组织与 BYOK 自有渠道')}</span>
            {currentOrg && (
              <Tag color={isTeamOrg ? 'indigo' : 'default'}>
                当前：{currentOrg.name} · {UNIFIED_ROLE_META[myOrgRole].orgLabel}
              </Tag>
            )}
          </Space>
        }
      >
        <Tabs
          items={[
            {
              key: 'members',
              label: t('team.members', '团队成员与组织'),
              children: (
                <Space direction="vertical" size={16} style={{ width: '100%' }}>
                  <Space wrap>
                    {canManageOrg && (
                      <Button type="primary" icon={<PlusOutlined />} onClick={() => setMemberModalOpen(true)}>
                        {t('team.invite_member', '邀请成员')}
                      </Button>
                    )}
                    <Button icon={<PlusOutlined />} onClick={() => setOrgModalOpen(true)}>
                      {t('team.create_org', '新建团队组织')}
                    </Button>
                    <Button icon={<LoginOutlined />} onClick={() => setJoinModalOpen(true)}>
                      {t('team.join_org', '加入团队组织')}
                    </Button>
                  </Space>

                  {isMobile ? (
                    <MobileCardList
                      loading={loading}
                      rowKey="user_id"
                      dataSource={members}
                      pagination={false}
                      renderCard={(row: any) => {
                        const targetRole = normalizeUnifiedRole(row.role);
                        const roleMeta = UNIFIED_ROLE_META[targetRole];
                        const canRemove =
                          canManageOrg &&
                          targetRole !== 'superadmin' &&
                          (myOrgRole === 'superadmin' || targetRole !== 'admin');
                        return (
                          <MobileCard
                            title={<span style={{ wordBreak: 'break-all' }}>{row.email}</span>}
                            extra={<Tag color={roleMeta.color}>{roleMeta.orgLabel}</Tag>}
                          >
                            <CardRow label="User ID">{row.user_id}</CardRow>
                            {canRemove && (
                              <CardActions>
                                <Popconfirm
                                  title={t('common.confirm_delete', '确认移除该成员？')}
                                  onConfirm={async () => {
                                    await coreApi.delete(`/org/members/${row.user_id}`);
                                    await loadAll();
                                  }}
                                >
                                  <Button size="small" danger icon={<DeleteOutlined />}>
                                    {t('common.remove', '移除')}
                                  </Button>
                                </Popconfirm>
                              </CardActions>
                            )}
                          </MobileCard>
                        );
                      }}
                    />
                  ) : (
                    <Table
                      loading={loading}
                      rowKey="user_id"
                      dataSource={members}
                      pagination={false}
                      scroll={{ x: 'max-content' }}
                      columns={[
                        { title: 'User ID', dataIndex: 'user_id', width: 90 },
                        { title: t('auth.email', '邮箱'), dataIndex: 'email' },
                        {
                          title: t('common.role', '统一角色'),
                          dataIndex: 'role',
                          width: 210,
                          render: (v: string) => {
                            const meta = UNIFIED_ROLE_META[normalizeUnifiedRole(v)];
                            return <Tag color={meta.color}>{meta.orgLabel}</Tag>;
                          },
                        },
                        {
                          title: t('common.actions', '操作'),
                          width: 100,
                          render: (_: unknown, row: any) => {
                            const targetRole = normalizeUnifiedRole(row.role);
                            const canRemove =
                              canManageOrg &&
                              targetRole !== 'superadmin' &&
                              (myOrgRole === 'superadmin' || targetRole !== 'admin');
                            return canRemove ? (
                              <Popconfirm
                                title={t('common.confirm_delete', '确认移除该成员？')}
                                onConfirm={async () => {
                                  await coreApi.delete(`/org/members/${row.user_id}`);
                                  await loadAll();
                                }}
                              >
                                <Button size="small" danger icon={<DeleteOutlined />} />
                              </Popconfirm>
                            ) : null;
                          },
                        },
                      ]}
                    />
                  )}

                  {isTeamOrg && canManageOrg && (
                    <Card
                      size="small"
                      title={
                        <Space>
                          <SettingOutlined />
                          <span>团队注册与自助加入设置</span>
                        </Space>
                      }
                      extra={
                        <Button
                          type="primary"
                          size="small"
                          loading={savingJoin}
                          onClick={() => void onSaveJoinSettings(false)}
                        >
                          保存加入设置
                        </Button>
                      }
                    >
                      <Form form={joinSettingsForm} layout="vertical">
                        <Space wrap size={24}>
                          <Form.Item
                            name="allow_join"
                            label="允许注册用户加入本团队"
                            valuePropName="checked"
                            style={{ marginBottom: 8 }}
                          >
                            <Switch />
                          </Form.Item>
                          <Form.Item
                            name="join_public"
                            label="公开展示（注册页/控制台免输码直加）"
                            valuePropName="checked"
                            style={{ marginBottom: 8 }}
                          >
                            <Switch />
                          </Form.Item>
                          <Form.Item
                            name="join_default_role"
                            label="新加入成员默认角色"
                            style={{ marginBottom: 8, minWidth: 210 }}
                          >
                            <Select
                              options={[
                                { value: 'user', label: UNIFIED_ROLE_META.user.orgLabel },
                                { value: 'support', label: UNIFIED_ROLE_META.support.orgLabel },
                              ]}
                            />
                          </Form.Item>
                        </Space>

                        {joinSettings?.join_code && (
                          <div style={{ marginTop: 12 }}>
                            <Space wrap>
                              <Typography.Text type="secondary">团队加入码：</Typography.Text>
                              <Tag color="indigo" style={{ fontFamily: 'monospace', fontSize: 13 }}>
                                {joinSettings.join_code}
                              </Tag>
                              <Button
                                size="small"
                                icon={<CopyOutlined />}
                                onClick={async () => {
                                  if (await copyToClipboard(joinSettings.join_code)) {
                                    message.success('已复制团队加入码');
                                  }
                                }}
                              >
                                复制加入码
                              </Button>
                              <Button
                                size="small"
                                icon={<CopyOutlined />}
                                onClick={async () => {
                                  const link = `${window.location.origin}/register?team_code=${encodeURIComponent(joinSettings.join_code)}`;
                                  if (await copyToClipboard(link)) {
                                    message.success('已复制邀请注册链接');
                                  }
                                }}
                              >
                                复制注册邀请链接
                              </Button>
                              <Popconfirm
                                title="确认重置团队加入码？旧加入码将立即失效。"
                                onConfirm={() => onSaveJoinSettings(true)}
                              >
                                <Button size="small" icon={<ReloadOutlined />} loading={savingJoin}>
                                  重置加入码
                                </Button>
                              </Popconfirm>
                            </Space>
                          </div>
                        )}
                      </Form>
                    </Card>
                  )}

                  <Divider style={{ margin: '8px 0' }} />
                  <Typography.Title level={5} style={{ margin: 0 }}>
                    {t('team.my_orgs', '我的组织')}
                  </Typography.Title>
                  <Space wrap style={{ width: '100%' }}>
                    {orgs.map((o) => {
                      const oid = Number(o.org_id ?? o.id);
                      const active = oid === Number(user?.org_id);
                      const roleMeta = UNIFIED_ROLE_META[normalizeUnifiedRole(o.role)];
                      return (
                        <Card
                          key={oid}
                          size="small"
                          style={{
                            minWidth: isMobile ? 0 : 250,
                            width: isMobile ? '100%' : undefined,
                            borderColor: active ? '#6366f1' : undefined,
                          }}
                        >
                          <Space direction="vertical" size={6} style={{ width: '100%' }}>
                            <Space style={{ justifyContent: 'space-between', width: '100%' }}>
                              <Typography.Text strong>{o.name}</Typography.Text>
                              <Tag>{Number(o.kind) === 1 ? '团队' : '个人'}</Tag>
                            </Space>
                            <Space style={{ justifyContent: 'space-between', width: '100%' }}>
                              <Tag color={roleMeta.color}>{roleMeta.orgLabel}</Tag>
                              {active ? (
                                <Tag color="indigo">当前使用</Tag>
                              ) : (
                                <Button
                                  size="small"
                                  type="link"
                                  icon={<SwapOutlined />}
                                  onClick={() => void handleSwitchOrg(oid)}
                                >
                                  切换
                                </Button>
                              )}
                            </Space>
                          </Space>
                        </Card>
                      );
                    })}
                  </Space>
                </Space>
              ),
            },
            {
              key: 'byok',
              label: (
                <span>
                  <CloudOutlined /> {t('team.byok_private', 'BYOK 私有渠道')}
                </span>
              ),
              children: (
                <Space direction="vertical" size={12} style={{ width: '100%' }}>
                  {canManageOrg ? (
                    <Button type="primary" icon={<PlusOutlined />} onClick={() => setByokModalOpen(true)}>
                      {t('team.add_byok', '添加 BYOK 渠道')}
                    </Button>
                  ) : (
                    <Tag color="cyan">仅组织拥有者或团队管理员可修改 BYOK 渠道</Tag>
                  )}
                  {isMobile ? (
                    <MobileCardList
                      loading={loading}
                      rowKey="id"
                      dataSource={byoks}
                      renderCard={(row: any) => (
                        <MobileCard
                          title={row.name}
                          extra={
                            <Tag color={row.status === 1 ? 'green' : 'default'}>
                              {row.status === 1 ? 'ON' : 'OFF'}
                            </Tag>
                          }
                        >
                          <CardRow label="Provider">
                            <Tag style={{ margin: 0 }}>{row.provider}</Tag>
                          </CardRow>
                          <CardRow label="Base URL">
                            <span style={{ wordBreak: 'break-all' }}>{row.base_url || '-'}</span>
                          </CardRow>
                          <CardRow label="Models">
                            <span style={{ wordBreak: 'break-all' }}>
                              {Array.isArray(row.models) ? row.models.join(', ') : String(row.models || '*')}
                            </span>
                          </CardRow>
                          {canManageOrg && (
                            <CardActions>
                              <Popconfirm
                                title={t('common.confirm_delete', '确认删除 BYOK 渠道？')}
                                onConfirm={async () => {
                                  await coreApi.delete(`/org/byok-channels/${row.id}`);
                                  await loadAll();
                                }}
                              >
                                <Button size="small" danger icon={<DeleteOutlined />}>
                                  {t('common.delete', '删除')}
                                </Button>
                              </Popconfirm>
                            </CardActions>
                          )}
                        </MobileCard>
                      )}
                    />
                  ) : (
                    <Table
                      loading={loading}
                      rowKey="id"
                      dataSource={byoks}
                      scroll={{ x: 'max-content' }}
                      columns={[
                        { title: t('common.name', '名称'), dataIndex: 'name' },
                        { title: 'Provider', dataIndex: 'provider', render: (v: string) => <Tag>{v}</Tag> },
                        { title: 'Base URL', dataIndex: 'base_url', ellipsis: true },
                        {
                          title: 'Models',
                          dataIndex: 'models',
                          ellipsis: true,
                          render: (v: any) => (Array.isArray(v) ? v.join(', ') : String(v || '*')),
                        },
                        {
                          title: t('common.status', '状态'),
                          dataIndex: 'status',
                          render: (v: number) => <Tag color={v === 1 ? 'green' : 'default'}>{v === 1 ? 'ON' : 'OFF'}</Tag>,
                        },
                        ...(canManageOrg
                          ? [
                              {
                                title: t('common.actions', '操作'),
                                width: 90,
                                render: (_: unknown, row: any) => (
                                  <Popconfirm
                                    title={t('common.confirm_delete', '确认删除 BYOK 渠道？')}
                                    onConfirm={async () => {
                                      await coreApi.delete(`/org/byok-channels/${row.id}`);
                                      await loadAll();
                                    }}
                                  >
                                    <Button size="small" danger icon={<DeleteOutlined />} />
                                  </Popconfirm>
                                ),
                              },
                            ]
                          : []),
                      ]}
                    />
                  )}
                </Space>
              ),
            },
            {
              key: 'alert',
              label: (
                <span>
                  <BellOutlined /> {t('team.balance_alert', '余额预警')}
                </span>
              ),
              children: (
                <Form form={alertForm} layout="vertical" style={{ maxWidth: 460 }}>
                  <Form.Item name="low_balance_alert_usd" label={t('team.threshold_usd', '低余额邮件预警阈值 ($，0=关闭)')}>
                    <InputNumber min={0} step={1} style={{ width: '100%' }} disabled={!canManageOrg} />
                  </Form.Item>
                  {canManageOrg ? (
                    <Button type="primary" onClick={onSaveAlert}>
                      {t('common.save', '保存配置')}
                    </Button>
                  ) : (
                    <Tag color="cyan">仅组织拥有者或团队管理员可修改余额预警阈值</Tag>
                  )}
                </Form>
              ),
            },
          ]}
        />
      </Card>

      <Modal title={t('team.create_org', '新建团队组织')} open={orgModalOpen} onCancel={() => setOrgModalOpen(false)} onOk={onCreateOrg}>
        <Form form={orgForm} layout="vertical">
          <Form.Item name="name" label={t('team.org_name', '团队名称')} rules={[{ required: true }]}>
            <Input maxLength={64} placeholder="如：AI 研发一部" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={t('team.join_org', '加入团队组织')}
        open={joinModalOpen}
        onCancel={() => setJoinModalOpen(false)}
        footer={null}
      >
        <Space direction="vertical" size={16} style={{ width: '100%' }}>
          <Form form={joinForm} layout={isMobile ? 'vertical' : 'inline'} onFinish={onJoinByCode} style={{ width: '100%' }}>
            <Form.Item
              name="join_code"
              rules={[{ required: true, message: '请输入团队加入码' }]}
              style={isMobile ? { width: '100%', marginBottom: 8 } : { flex: 1 }}
            >
              <Input placeholder="输入团队加入码（如 TM-XXXXXXXX）" />
            </Form.Item>
            <Form.Item style={{ marginInlineEnd: 0, marginBottom: 0 }}>
              <Button type="primary" htmlType="submit" loading={joining} block={isMobile}>
                凭码加入
              </Button>
            </Form.Item>
          </Form>

          <Divider style={{ margin: '4px 0' }}>公开开放加入的团队</Divider>
          <List
            size="small"
            locale={{ emptyText: '暂无公开开放加入的团队组织' }}
            dataSource={publicTeams}
            renderItem={(team: any) => {
              const joined = myOrgIds.has(Number(team.org_id));
              const roleMeta = UNIFIED_ROLE_META[normalizeUnifiedRole(team.join_default_role)];
              return (
                <List.Item
                  actions={[
                    joined ? (
                      <Tag key="joined" color="green">
                        已加入
                      </Tag>
                    ) : (
                      <Button
                        key="join"
                        size="small"
                        type="primary"
                        loading={joining}
                        onClick={() => void onJoinPublicTeam(Number(team.org_id))}
                      >
                        直接加入
                      </Button>
                    ),
                  ]}
                >
                  <List.Item.Meta
                    title={team.name}
                    description={`成员 ${team.member_count}${team.max_members > 0 ? `/${team.max_members}` : ''} · 加入角色：${roleMeta.label}`}
                  />
                </List.Item>
              );
            }}
          />
        </Space>
      </Modal>

      <Modal title={t('team.invite_member', '邀请成员')} open={memberModalOpen} onCancel={() => setMemberModalOpen(false)} onOk={onAddMember}>
        <Form form={memberForm} layout="vertical" initialValues={{ role: 'user' }}>
          <Form.Item name="email" label={t('auth.email', '成员邮箱')} rules={[{ required: true, type: 'email' }]}>
            <Input />
          </Form.Item>
          <Form.Item name="role" label={t('common.role', '成员角色')}>
            <Select options={inviteRoleOptions} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal title={t('team.add_byok', '添加 BYOK 渠道')} open={byokModalOpen} onCancel={() => setByokModalOpen(false)} onOk={onCreateByok}>
        <Form form={byokForm} layout="vertical" initialValues={{ provider: 'openai' }}>
          <Form.Item name="name" label={t('common.name', '渠道名称')} rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Form.Item name="provider" label="Provider" rules={[{ required: true }]}>
            <Select
              options={[
                { value: 'openai', label: 'OpenAI' },
                { value: 'anthropic', label: 'Anthropic' },
                { value: 'gemini', label: 'Google Gemini' },
                { value: 'volcengine', label: 'Volcengine / Seedance' },
              ]}
            />
          </Form.Item>
          <Form.Item name="base_url" label="Base URL" rules={[{ required: true }]}>
            <Input placeholder="https://api.openai.com/v1" />
          </Form.Item>
          <Form.Item name="api_key" label="API Key" rules={[{ required: true }]}>
            <Input.Password />
          </Form.Item>
          <Form.Item name="models" label={t('team.models', '支持模型 (逗号分隔)')}>
            <Input placeholder="gpt-4o,gpt-4o-mini" />
          </Form.Item>
        </Form>
      </Modal>
    </Space>
  );
};

export default TeamByokPage;
