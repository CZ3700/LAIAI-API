import React, { useEffect, useState } from 'react';
import { Button, Card, Form, Grid, Input, InputNumber, Modal, Radio, Select, Space, Switch, Table, Tabs, Tag, Typography, message } from 'antd';
import { DollarOutlined, PlusOutlined, SafetyOutlined, SettingOutlined, TeamOutlined } from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { coreApi } from '../../utils/request';
import { useAuthStore } from '../../store/auth';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';

const ROLE_COLORS: Record<string, string> = {
  superadmin: 'purple',
  admin: 'blue',
  support: 'cyan',
  user: 'default',
};

const ROLE_LABELS: Record<string, string> = {
  superadmin: '超级管理员 (superadmin)',
  admin: '管理员 (admin)',
  support: '客服支持 (support)',
  user: '普通用户 (user)',
};

export const UsersOrgsPage: React.FC = () => {
  const { t } = useTranslation();
  const screens = Grid.useBreakpoint();
  const isMobile = Boolean(screens.xs);
  const currentUser = useAuthStore((s) => s.user);
  const currentUserId = Number(currentUser?.id || 0);
  const isSuperAdmin =
    currentUser?.plat_role === 'superadmin' ||
    (!currentUser?.plat_role && String(currentUser?.role || '') === 'superadmin');

  const [loading, setLoading] = useState(true);
  const [users, setUsers] = useState<any[]>([]);
  const [total, setTotal] = useState(0);
  const [page, setPage] = useState(1);
  const [kw, setKw] = useState('');
  const [orgs, setOrgs] = useState<any[]>([]);

  const [creditOrg, setCreditOrg] = useState<{ id: number; label: string } | null>(null);
  const [form] = Form.useForm();

  const [createOpen, setCreateOpen] = useState(false);
  const [createSubmitting, setCreateSubmitting] = useState(false);
  const [createForm] = Form.useForm();

  const [roleTarget, setRoleTarget] = useState<any | null>(null);
  const [roleSubmitting, setRoleSubmitting] = useState(false);
  const [roleForm] = Form.useForm();

  const [createOrgOpen, setCreateOrgOpen] = useState(false);
  const [createOrgSubmitting, setCreateOrgSubmitting] = useState(false);
  const [createOrgForm] = Form.useForm();

  const [joinTarget, setJoinTarget] = useState<any | null>(null);
  const [joinSubmitting, setJoinSubmitting] = useState(false);
  const [joinForm] = Form.useForm();

  const loadUsers = async (p = page, q = kw) => {
    setLoading(true);
    try {
      const res: any = await coreApi.get('/admin/users', { params: { page: p, ...(q ? { q } : {}) } });
      setUsers(Array.isArray(res?.items) ? res.items : []);
      setTotal(Number(res?.total || 0));
    } finally {
      setLoading(false);
    }
  };
  const loadOrgs = async () => {
    const res: any = await coreApi.get('/admin/orgs');
    setOrgs(Array.isArray(res?.orgs) ? res.orgs : []);
  };

  useEffect(() => {
    void loadUsers(1, '');
    void loadOrgs();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const onCredit = async () => {
    if (!creditOrg) return;
    const v = await form.validateFields();
    await coreApi.post('/admin/credits', {
      org_id: creditOrg.id,
      mode: v.mode,
      amount_usd: String(v.amount_usd),
      reason: v.reason.trim(),
      idempotency_key: `ui-${creditOrg.id}-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`,
    });
    message.success(t('common.saved', '调账成功'));
    setCreditOrg(null);
    form.resetFields();
    await Promise.all([loadUsers(), loadOrgs()]);
  };

  const openCreateModal = () => {
    createForm.resetFields();
    createForm.setFieldsValue({ role: 'user', group: 'default' });
    setCreateOpen(true);
  };

  const onCreateUser = async () => {
    try {
      const v = await createForm.validateFields();
      setCreateSubmitting(true);
      try {
        await coreApi.post('/admin/users', {
          email: String(v.email || '').trim(),
          password: String(v.password || ''),
          display_name: String(v.display_name || '').trim(),
          role: v.role || 'user',
          group: String(v.group || 'default').trim() || 'default',
          admin_remark: String(v.admin_remark || '').trim(),
        });
        message.success(t('admin.user_created', '用户创建成功'));
        setCreateOpen(false);
        createForm.resetFields();
        setPage(1);
        await Promise.all([loadUsers(1, kw), loadOrgs()]);
      } finally {
        setCreateSubmitting(false);
      }
    } catch {
      // form validation or coreApi error interceptor already surfaced feedback
    }
  };

  const openRoleModal = (record: any) => {
    setRoleTarget(record);
    roleForm.setFieldsValue({ role: record.role || 'user' });
  };

  const onSaveRole = async () => {
    if (!roleTarget) return;
    try {
      const v = await roleForm.validateFields();
      setRoleSubmitting(true);
      try {
        await coreApi.post(`/admin/users/${roleTarget.id}/role`, { role: v.role });
        message.success(t('admin.role_updated', '用户角色已更新'));
        setRoleTarget(null);
        roleForm.resetFields();
        await loadUsers();
      } finally {
        setRoleSubmitting(false);
      }
    } catch {
      // validation or coreApi interceptor handles message display
    }
  };

  const openCreateOrgModal = () => {
    createOrgForm.resetFields();
    createOrgForm.setFieldsValue({
      allow_join: true,
      join_public: false,
      join_default_role: 'user',
      group: 'default',
    });
    setCreateOrgOpen(true);
  };

  const onCreateTeamOrg = async () => {
    try {
      const v = await createOrgForm.validateFields();
      setCreateOrgSubmitting(true);
      try {
        await coreApi.post('/admin/orgs', {
          name: String(v.name || '').trim(),
          owner_email: String(v.owner_email || '').trim(),
          group: String(v.group || 'default').trim() || 'default',
          allow_join: Boolean(v.allow_join),
          join_public: Boolean(v.allow_join && v.join_public),
          join_default_role: v.join_default_role || 'user',
        });
        message.success('团队组织创建成功');
        setCreateOrgOpen(false);
        createOrgForm.resetFields();
        await loadOrgs();
      } finally {
        setCreateOrgSubmitting(false);
      }
    } catch {
      // handled
    }
  };

  const openJoinModal = (org: any) => {
    setJoinTarget(org);
    joinForm.setFieldsValue({
      allow_join: Boolean(org.allow_join),
      join_public: Boolean(org.join_public),
      join_default_role: org.join_default_role || 'user',
    });
  };

  const onSaveOrgJoin = async (regenerateCode = false) => {
    if (!joinTarget) return;
    try {
      const v = await joinForm.validateFields();
      setJoinSubmitting(true);
      try {
        const res: any = await coreApi.put(`/admin/orgs/${joinTarget.id}/join-settings`, {
          allow_join: Boolean(v.allow_join),
          join_public: Boolean(v.allow_join && v.join_public),
          join_default_role: v.join_default_role || 'user',
          regenerate_code: regenerateCode,
        });
        message.success(regenerateCode ? '加入码已重置' : '组织加入策略已保存');
        setJoinTarget({ ...joinTarget, ...res });
        await loadOrgs();
      } finally {
        setJoinSubmitting(false);
      }
    } catch {
      // handled
    }
  };

  const roleOptions = [
    { value: 'user', label: ROLE_LABELS.user },
    { value: 'support', label: ROLE_LABELS.support, disabled: !isSuperAdmin },
    { value: 'admin', label: ROLE_LABELS.admin, disabled: !isSuperAdmin },
    { value: 'superadmin', label: ROLE_LABELS.superadmin, disabled: !isSuperAdmin },
  ];

  return (
    <Card title={<Space><TeamOutlined />{t('admin.users', '用户与组织')}</Space>}>
      <Tabs items={[
        {
          key: 'users', label: t('admin.users', '用户'),
          children: (
            <Space direction="vertical" style={{ width: '100%' }}>
              <div style={{ display: 'flex', flexDirection: isMobile ? 'column' : 'row', flexWrap: 'wrap', justifyContent: 'space-between', alignItems: isMobile ? 'stretch' : 'center', gap: 10 }}>
                <Input.Search allowClear placeholder={t('admin.search_user_placeholder', '邮箱 / 昵称 / ID')} style={{ width: isMobile ? '100%' : 280 }} value={kw}
                  onChange={(e) => setKw(e.target.value)} onSearch={(v) => { setPage(1); void loadUsers(1, v); }} />
                <Button type="primary" icon={<PlusOutlined />} onClick={openCreateModal} block={isMobile}>
                  {t('admin.create_user', '新增用户')}
                </Button>
              </div>
              {isMobile ? (
                <MobileCardList
                  loading={loading}
                  rowKey="id"
                  dataSource={users}
                  pagination={{ current: page, pageSize: 30, total, onChange: (p) => { setPage(p); void loadUsers(p); } }}
                  renderCard={(r: any) => (
                    <MobileCard
                      title={<span style={{ wordBreak: 'break-all' }}>{r.email}</span>}
                      extra={<Tag color={r.status === 1 ? 'green' : 'red'}>{r.status === 1 ? t('common.active', 'active') : t('admin.banned', 'banned')}</Tag>}
                    >
                      <CardRow label="ID">{r.id}</CardRow>
                      {(r.display_name || r.admin_remark) && (
                        <CardRow label={t('admin.display_name', '昵称 / 备注')}>
                          <span style={{ wordBreak: 'break-word' }}>{[r.display_name, r.admin_remark].filter(Boolean).join(' · ')}</span>
                        </CardRow>
                      )}
                      <CardRow label={t('common.role', '角色')}>
                        <Tag color={ROLE_COLORS[r.role] || 'default'} style={{ margin: 0 }}>{r.role || 'user'}</Tag>
                      </CardRow>
                      <CardRow label={t('admin.group', '分组')}>
                        <Tag style={{ margin: 0 }}>{r.group || 'default'}</Tag>
                      </CardRow>
                      <CardRow label={t('wallet.balance', '余额 ($)')}>${Number(r.balance || 0).toFixed(4)}</CardRow>
                      <CardActions>
                        <Space wrap size={6} style={{ justifyContent: 'flex-end' }}>
                          <Button size="small" icon={<DollarOutlined />} disabled={!r.org_id}
                            onClick={() => setCreditOrg({ id: r.org_id, label: r.email })}>{t('admin.adjust', '调账')}</Button>
                          <Button
                            size="small"
                            icon={<SafetyOutlined />}
                            disabled={!isSuperAdmin || (currentUserId > 0 && Number(r.id) === currentUserId)}
                            onClick={() => openRoleModal(r)}
                          >
                            {t('admin.assign_role', '角色')}
                          </Button>
                          <Button size="small" danger={r.status === 1} onClick={async () => {
                            await coreApi.post(`/admin/users/${r.id}/manage`, { action: r.status === 1 ? 'ban' : 'unban' });
                            await loadUsers();
                          }}>{r.status === 1 ? t('admin.ban', '封禁') : t('admin.unban', '解封')}</Button>
                        </Space>
                      </CardActions>
                    </MobileCard>
                  )}
                />
              ) : (
                <Table loading={loading} rowKey="id" dataSource={users} scroll={{ x: 1020 }}
                  pagination={{ current: page, pageSize: 30, total, showSizeChanger: false, onChange: (p) => { setPage(p); void loadUsers(p); } }}
                  columns={[
                    { title: 'ID', dataIndex: 'id', width: 70 },
                    {
                      title: t('auth.email', '邮箱 / 昵称'),
                      dataIndex: 'email',
                      render: (v: string, r: any) => (
                        <div style={{ lineHeight: 1.35 }}>
                          <div style={{ fontWeight: 500 }}>{v}</div>
                          {(r.display_name || r.admin_remark) && (
                            <Typography.Text type="secondary" style={{ fontSize: 12 }}>
                              {[r.display_name, r.admin_remark].filter(Boolean).join(' · ')}
                            </Typography.Text>
                          )}
                        </div>
                      ),
                    },
                    {
                      title: t('common.role', '角色'),
                      dataIndex: 'role',
                      width: 115,
                      render: (v: string) => <Tag color={ROLE_COLORS[v] || 'default'}>{v || 'user'}</Tag>,
                    },
                    { title: t('admin.group', '分组'), dataIndex: 'group', width: 100, render: (v: string) => <Tag>{v || 'default'}</Tag> },
                    { title: t('wallet.balance', '余额 ($)'), dataIndex: 'balance', width: 110, render: (v: any) => Number(v || 0).toFixed(4) },
                    { title: t('common.status', '状态'), dataIndex: 'status', width: 90, render: (v: number) => <Tag color={v === 1 ? 'green' : 'red'}>{v === 1 ? t('common.active', 'active') : t('admin.banned', 'banned')}</Tag> },
                    { title: t('common.actions', '操作'), width: 250, fixed: 'right', render: (_: unknown, r: any) => (
                      <Space size={4}>
                        <Button size="small" icon={<DollarOutlined />} disabled={!r.org_id}
                          onClick={() => setCreditOrg({ id: r.org_id, label: r.email })}>{t('admin.adjust', '调账')}</Button>
                        <Button
                          size="small"
                          icon={<SafetyOutlined />}
                          disabled={!isSuperAdmin || (currentUserId > 0 && Number(r.id) === currentUserId)}
                          onClick={() => openRoleModal(r)}
                        >
                          {t('admin.assign_role', '角色')}
                        </Button>
                        <Button size="small" danger={r.status === 1} onClick={async () => {
                          await coreApi.post(`/admin/users/${r.id}/manage`, { action: r.status === 1 ? 'ban' : 'unban' });
                          await loadUsers();
                        }}>{r.status === 1 ? t('admin.ban', '封禁') : t('admin.unban', '解封')}</Button>
                      </Space>
                    ) },
                  ]} />
              )}
            </Space>
          ),
        },
        {
          key: 'orgs', label: t('admin.orgs', '组织'),
          children: (
            <Space direction="vertical" style={{ width: '100%' }}>
              <div style={{ display: 'flex', justifyContent: isMobile ? 'stretch' : 'flex-end' }}>
                <Button type="primary" icon={<PlusOutlined />} onClick={openCreateOrgModal} block={isMobile}>
                  新建团队组织
                </Button>
              </div>
              {isMobile ? (
                <MobileCardList
                  rowKey="id"
                  dataSource={orgs}
                  renderCard={(r: any) => (
                    <MobileCard
                      title={r.name}
                      extra={<Tag color={r.kind === 1 ? 'indigo' : 'default'}>{r.kind === 1 ? '团队' : '个人'}</Tag>}
                    >
                      <CardRow label="ID">{r.id}</CardRow>
                      <CardRow label={t('admin.owner', '拥有者')}>
                        <span style={{ wordBreak: 'break-all' }}>{r.owner_email || '-'}</span>
                      </CardRow>
                      <CardRow label={t('admin.group', 'Group')}>
                        <Tag style={{ margin: 0 }}>{r.group}</Tag>
                      </CardRow>
                      {r.kind === 1 && (
                        <CardRow label="注册加入">
                          {!r.allow_join ? (
                            <Tag style={{ margin: 0 }}>禁止自助加入</Tag>
                          ) : (
                            <Space direction="vertical" size={2} align="end">
                              <Tag color={r.join_public ? 'green' : 'blue'} style={{ margin: 0 }}>
                                {r.join_public ? '公开开放' : '凭加入码'} · {r.join_default_role || 'user'}
                              </Tag>
                              {r.join_code && (
                                <Typography.Text copyable style={{ fontSize: 11, fontFamily: 'monospace' }}>
                                  {r.join_code}
                                </Typography.Text>
                              )}
                            </Space>
                          )}
                        </CardRow>
                      )}
                      <CardRow label={t('wallet.balance', '余额 ($)')}>${Number(r.balance || 0).toFixed(4)}</CardRow>
                      <CardRow label={t('admin.spend', '累计消耗 ($)')}>${Number(r.spend || 0).toFixed(4)}</CardRow>
                      <CardRow label={t('admin.calls', '调用数')}>{r.calls ?? 0}</CardRow>
                      <CardActions>
                        <Button size="small" icon={<DollarOutlined />} onClick={() => setCreditOrg({ id: r.id, label: r.name })}>{t('admin.adjust', '调账')}</Button>
                        {r.kind === 1 && (
                          <Button size="small" icon={<SettingOutlined />} onClick={() => openJoinModal(r)}>加入设置</Button>
                        )}
                      </CardActions>
                    </MobileCard>
                  )}
                />
              ) : (
                <Table rowKey="id" dataSource={orgs} scroll={{ x: 1120 }}
                  columns={[
                    { title: 'ID', dataIndex: 'id', width: 70 },
                    { title: t('common.name', '名称'), dataIndex: 'name' },
                    {
                      title: '类型',
                      dataIndex: 'kind',
                      width: 90,
                      render: (v: number) => <Tag color={v === 1 ? 'indigo' : 'default'}>{v === 1 ? '团队' : '个人'}</Tag>,
                    },
                    { title: t('admin.owner', '拥有者 (superadmin)'), dataIndex: 'owner_email' },
                    { title: t('admin.group', 'Group'), dataIndex: 'group', width: 100, render: (v: string) => <Tag>{v}</Tag> },
                    {
                      title: '注册用户加入',
                      width: 210,
                      render: (_: unknown, r: any) => {
                        if (r.kind !== 1) return <Typography.Text type="secondary">-</Typography.Text>;
                        if (!r.allow_join) return <Tag>禁止自助加入</Tag>;
                        return (
                          <Space direction="vertical" size={2}>
                            <Tag color={r.join_public ? 'green' : 'blue'}>
                              {r.join_public ? '公开开放' : '凭加入码'} · {r.join_default_role || 'user'}
                            </Tag>
                            {r.join_code && (
                              <Typography.Text copyable style={{ fontSize: 11, fontFamily: 'monospace' }}>
                                {r.join_code}
                              </Typography.Text>
                            )}
                          </Space>
                        );
                      },
                    },
                    { title: t('wallet.balance', '余额 ($)'), dataIndex: 'balance', width: 110, render: (v: any) => Number(v || 0).toFixed(4) },
                    { title: t('admin.spend', '累计消耗 ($)'), dataIndex: 'spend', width: 120, render: (v: any) => Number(v || 0).toFixed(4) },
                    { title: t('admin.calls', '调用数'), dataIndex: 'calls', width: 90 },
                    {
                      title: t('common.actions', '操作'),
                      width: 190,
                      fixed: 'right',
                      render: (_: unknown, r: any) => (
                        <Space size={4}>
                          <Button size="small" icon={<DollarOutlined />} onClick={() => setCreditOrg({ id: r.id, label: r.name })}>{t('admin.adjust', '调账')}</Button>
                          {r.kind === 1 && (
                            <Button size="small" icon={<SettingOutlined />} onClick={() => openJoinModal(r)}>加入设置</Button>
                          )}
                        </Space>
                      ),
                    },
                  ]} />
              )}
            </Space>
          ),
        },
      ]} />

      <Modal title={t('admin.create_user', '新增用户')} open={createOpen}
        confirmLoading={createSubmitting} onCancel={() => setCreateOpen(false)} onOk={onCreateUser}>
        <Form form={createForm} layout="vertical" initialValues={{ role: 'user', group: 'default' }}>
          <Form.Item
            name="email"
            label={t('auth.email', '邮箱')}
            rules={[
              { required: true, message: t('auth.email_required', '请输入邮箱') },
              { type: 'email', message: t('auth.email_invalid', '请输入合法邮箱地址') },
            ]}
          >
            <Input placeholder="user@example.com" />
          </Form.Item>
          <Form.Item name="display_name" label={t('admin.display_name', '昵称（可选）')}>
            <Input placeholder={t('admin.display_name_ph', '留空默认取邮箱前缀')} />
          </Form.Item>
          <Form.Item
            name="password"
            label={t('auth.password', '初始密码')}
            rules={[
              { required: true, message: t('auth.password_required', '请输入初始密码') },
              { min: 8, message: t('auth.password_min_8', '密码至少需要 8 位字符') },
            ]}
          >
            <Input.Password placeholder="至少 8 位字符" />
          </Form.Item>
          <Form.Item
            name="role"
            label={t('admin.platform_role', '平台角色')}
            extra={!isSuperAdmin ? t('admin.role_superadmin_hint', '当前为普通管理员，仅超级管理员可直接创建 support/admin/superadmin 账号') : undefined}
            rules={[{ required: true }]}
          >
            <Select options={roleOptions} />
          </Form.Item>
          {isSuperAdmin && (
            <Form.Item name="group" label={t('admin.group', '计费分组')}>
              <Input placeholder="default" />
            </Form.Item>
          )}
          <Form.Item name="admin_remark" label={t('admin.remark', '运营备注（可选）')}>
            <Input.TextArea rows={2} maxLength={500} showCount placeholder={t('admin.remark_ph', '内部备注信息')} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal title={`${t('admin.assign_role', '修改用户角色')} - ${roleTarget?.email || ''}`} open={Boolean(roleTarget)}
        confirmLoading={roleSubmitting} onCancel={() => setRoleTarget(null)} onOk={onSaveRole}>
        <Form form={roleForm} layout="vertical">
          <Form.Item name="role" label={t('admin.platform_role', '平台角色')} rules={[{ required: true }]}>
            <Select options={roleOptions} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal title="新建团队组织" open={createOrgOpen} confirmLoading={createOrgSubmitting}
        onCancel={() => setCreateOrgOpen(false)} onOk={onCreateTeamOrg}>
        <Form form={createOrgForm} layout="vertical">
          <Form.Item name="name" label="团队名称" rules={[{ required: true, message: '请输入团队名称' }]}>
            <Input maxLength={64} placeholder="如：客户支持中心 /研发团队" />
          </Form.Item>
          <Form.Item name="owner_email" label="拥有者邮箱（可选，留空默认当前管理员）">
            <Input placeholder="owner@example.com" />
          </Form.Item>
          {isSuperAdmin && (
            <Form.Item name="group" label="计费分组">
              <Input placeholder="default" />
            </Form.Item>
          )}
          <Form.Item name="allow_join" label="允许注册用户加入该团队" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_public" label="公开在开放团队列表/注册页展示" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_default_role" label="新加入成员默认角色">
            <Select options={[
              { value: 'user', label: ROLE_LABELS.user },
              { value: 'support', label: ROLE_LABELS.support },
            ]} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={`团队加入设置 - ${joinTarget?.name || ''}`}
        open={Boolean(joinTarget)}
        onCancel={() => setJoinTarget(null)}
        footer={
          <Space>
            <Button onClick={() => setJoinTarget(null)}>关闭</Button>
            <Button loading={joinSubmitting} onClick={() => void onSaveOrgJoin(true)}>重置加入码</Button>
            <Button type="primary" loading={joinSubmitting} onClick={() => void onSaveOrgJoin(false)}>保存</Button>
          </Space>
        }
      >
        <Form form={joinForm} layout="vertical">
          <Form.Item name="allow_join" label="允许注册用户加入该团队" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_public" label="公开展示（注册页与控制台免输码直接加入）" valuePropName="checked">
            <Switch />
          </Form.Item>
          <Form.Item name="join_default_role" label="新加入成员默认角色">
            <Select options={[
              { value: 'user', label: ROLE_LABELS.user },
              { value: 'support', label: ROLE_LABELS.support },
            ]} />
          </Form.Item>
          {joinTarget?.join_code && (
            <Typography.Text copyable style={{ fontFamily: 'monospace' }}>
              当前加入码：{joinTarget.join_code}
            </Typography.Text>
          )}
        </Form>
      </Modal>

      <Modal title={`${t('admin.adjust', '余额调账')} - ${creditOrg?.label || ''}`} open={Boolean(creditOrg)}
        onCancel={() => setCreditOrg(null)} onOk={onCredit}>
        <Form form={form} layout="vertical" initialValues={{ mode: 'add' }}>
          <Form.Item name="mode" label={t('admin.adjust_mode', '模式')}>
            <Radio.Group
              style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}
              options={[
                { value: 'add', label: t('admin.adjust_add', '授信 (+)') },
                { value: 'subtract', label: t('admin.adjust_subtract', '扣减 (-)') },
                { value: 'override', label: t('admin.adjust_override', '订正为目标值') },
              ]}
            />
          </Form.Item>
          <Form.Item name="amount_usd" label={t('admin.amount_usd', '金额 ($)')} rules={[{ required: true }]}><InputNumber min={0} step={0.01} style={{ width: '100%' }} /></Form.Item>
          <Form.Item name="reason" label={t('admin.adjust_reason', '原因（写入审计）')} rules={[{ required: true }]}><Input /></Form.Item>
        </Form>
      </Modal>
    </Card>
  );
};

export default UsersOrgsPage;
