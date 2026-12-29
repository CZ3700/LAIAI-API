import React, { useEffect, useMemo, useRef, useState } from 'react';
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
  SwapOutlined,
} from '@ant-design/icons';
import { useTranslation } from 'react-i18next';
import { isAxiosError } from 'axios';
import {
  balanceAlertChanged, balanceAlertPayload, canManageOrganization, teamActions, type JoinSettings,
} from './teamActions';
import { TeamNotificationPanel } from './TeamNotificationPanel';
import { notificationCopy } from './notificationCopy';
import { teamCopy, teamErrorText } from './teamCopy';
import {
  byokFieldsToClear, canInviteRole, canRemoveMember, channelChangeConfirmed, currentTeamMatches,
  joinChangeConfirmed, joinSettingsRequest, managementDenied, removalConfirmed, switchConfirmed, teamScope, type TeamJoinSettings,
} from './teamInteraction';
import { teamWrite } from './teamRequest';
import './accountPages.css';
import './teamPage.css';
import { coreApi } from '../../utils/request';
import { accountCopy } from '../Auth/accountCopy';
import { accountError } from '../Auth/accountApi';
import { switchOrganization } from '../Auth/session';
import { byokModels, byokPayload, byokProviders, type ByokValues } from './byok';
import useAuthStore from '../../store/auth';
import { copyToClipboard } from '../../utils/clipboard';
import { normalizeUnifiedRole } from '../../utils/roles';
import MobileCardList, { MobileCard, CardRow, CardActions } from '../../components/MobileCardList';

export const TeamByokPage: React.FC = () => {
  const scope = useAuthStore(state => teamScope(state.user));
  return <TeamSettings key={scope} />;
};

function notifyMembershipChanged() {
  window.dispatchEvent(new Event('laiai:orgs-changed'));
}

const TeamSettings: React.FC = () => {
  const { t, i18n } = useTranslation();
  const copy = accountCopy(i18n.language);
  const notices = notificationCopy(i18n.language);
  const screens = Grid.useBreakpoint();
  const isMobile = screens.md === false;
  const compact = screens.lg === false;
  const team = teamCopy(i18n.language);
  const [activeTab, setActiveTab] = useState('members');
  const [notificationBusy, setNotificationBusy] = useState(false);
  const { user, setAuth } = useAuthStore();
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState(false);
  const [activeSwitch, setActiveSwitch] = useState<number | null>(null);
  const switchRequest = useRef<AbortController | null>(null);
  const loadVersion = useRef(0);
  const scopeAbort = useRef(new AbortController());
  const [orgs, setOrgs] = useState<any[]>([]);
  const [members, setMembers] = useState<any[]>([]);
  const [invitations, setInvitations] = useState<any[]>([]);
  const [sentInvitations, setSentInvitations] = useState<{ id: number; email: string; role: string }[]>([]);
  const [publicTeams, setPublicTeams] = useState<any[] | null>(null);
  const [byoks, setByoks] = useState<any[]>([]);
  const [channelLimit, setChannelLimit] = useState<number>();
  const [changingChannel, setChangingChannel] = useState<number | null>(null);
  const [busy, setBusy] = useState(new Set<string>());
  const reportError = (cause: unknown) => {
    if (isAxiosError(cause) || scopeAbort.current.signal.aborted) return;
    const reason = cause instanceof Error ? cause.message : '';
    if (managementDenied(reason)) refreshPermissions();
    message.error(teamErrorText(i18n.language, reason, i18n.t('common.action_failed')));
  };
  const [run] = useState(() => teamActions(setBusy, reportError));
  const blocked = loading || activeSwitch !== null;
  const writing = busy.size > 0 || changingChannel !== null || notificationBusy;
  const creatingChannel = busy.has('create-channel');
  const [savedThreshold, setSavedThreshold] = useState<string>();
  const [threshold, setThreshold] = useState<string | null>(null);
  const thresholdChanged = balanceAlertChanged(savedThreshold, threshold);
  const [joinSettings, setJoinSettings] = useState<TeamJoinSettings | null>(null);
  const savingJoin = busy.has('join-settings');

  const [orgModalOpen, setOrgModalOpen] = useState(false);
  const [joinModalOpen, setJoinModalOpen] = useState(false);
  const joining = busy.has('join');
  const [memberModalOpen, setMemberModalOpen] = useState(false);
  const [byokModalOpen, setByokModalOpen] = useState(false);

  const [orgForm] = Form.useForm();
  const [joinForm] = Form.useForm();
  const [joinSettingsForm] = Form.useForm<JoinSettings>();
  const [memberForm] = Form.useForm();
  const [byokForm] = Form.useForm<ByokValues>();
  const allowJoin = Form.useWatch('allow_join', joinSettingsForm);

  const currentOrg = useMemo(
    () => orgs.find((o) => Number(o.org_id ?? o.id) === Number(user?.org_id)) || null,
    [orgs, user?.org_id],
  );
  const myOrgRole = normalizeUnifiedRole(currentOrg?.role);
  const canManageOrg = joinSettings?.can_manage === true && canManageOrganization(myOrgRole);
  const isTeamOrg = Number(currentOrg?.kind) === 1;

  const roleLabels = {
    superadmin: t('team.owner'),
    admin: t('team.admin'),
    support: t('team.support'),
    user: t('team.member'),
  };
  const providerName = (id: string) => byokProviders[id as keyof typeof byokProviders] || id || '—';
  const modelList = (models: string | string[]) => (Array.isArray(models) ? models.join(', ') : models) || '—';
  const roleTag = (role: string) => <span className="team-role">{roleLabels[normalizeUnifiedRole(role)]}</span>;
  const channelStatus = (status: number, row: { id: number; name: string; provider: string }) => {
    const enabled = status === 1;
    const label = t(enabled ? 'common.enabled' : 'common.disabled');
    if (!canManageOrg) return <Tag color={enabled ? 'green' : 'default'}>{label}</Tag>;
    return (
      <Switch
        aria-label={row.name || row.provider || t('team.channel_name')}
        checked={enabled}
        loading={changingChannel === row.id}
        disabled={blocked || writing}
        onChange={async checked => {
          setChangingChannel(row.id);
          try {
            const updated = await teamWrite<{ id: number; status: number }>(scopeAbort.current.signal, 'patch',
              `/org/byok-channels/${row.id}`, { status: checked ? 1 : 0 },
            );
            if (!channelChangeConfirmed(row.id, checked, updated)) throw new Error('Unexpected channel');
            setByoks(previous => previous.map(item => item.id === updated.id ? { ...item, status: updated.status } : item));
          } catch (cause) {
            reportError(cause);
          } finally {
            setChangingChannel(null);
          }
        }}
      />
    );
  };

  const loadAll = async () => {
    const signal = scopeAbort.current.signal;
    if (signal.aborted) return;
    const version = ++loadVersion.current;
    setLoading(true);
    const read = <T,>(url: string) => coreApi.get<unknown, T>(url, { signal }).catch(() => null);
    try {
      const [oRes, mRes, iRes, pRes, jRes, bRes, aRes] = await Promise.all([
        read<{ orgs: any[]; current_org_id: number }>('/orgs'),
        read<{ members: any[] }>('/org/members'),
        read<{ invitations: any[] }>('/invitations'),
        read<{ orgs: any[] }>('/orgs/public'),
        read<TeamJoinSettings>('/org/join-settings'),
        read<{ channels: any[]; max: number }>('/org/byok-channels'),
        read<{ low_balance_alert_usd: string }>('/org/balance-alert'),
      ]);
      if (loadVersion.current !== version) return;
      const membership = Array.isArray(oRes?.orgs)
        ? oRes.orgs.find(org => Number(org.org_id ?? org.id) === Number(user?.org_id))
        : undefined;
      const sameOrg = currentTeamMatches(user?.org_id, oRes?.current_org_id, jRes?.org_id);
      const sent = sameOrg && jRes?.can_manage === true && canManageOrganization(membership?.role)
        ? await read<{ invitations: typeof sentInvitations }>('/org/invitations') : { invitations: [] };
      if (loadVersion.current !== version) return;
      setLoadError(!sameOrg || !membership || [mRes, iRes, pRes, bRes, aRes, sent].some(result => !result));
      setOrgs(Array.isArray(oRes?.orgs) ? oRes.orgs : []);
      setMembers(sameOrg && Array.isArray(mRes?.members) ? mRes.members : []);
      setInvitations(Array.isArray(iRes?.invitations) ? iRes.invitations : []);
      setSentInvitations(Array.isArray(sent?.invitations) ? sent.invitations : []);
      setPublicTeams(pRes ? (Array.isArray(pRes.orgs) ? pRes.orgs : []) : null);
      setJoinSettings(sameOrg ? jRes : null);
      setByoks(sameOrg && Array.isArray(bRes?.channels) ? bRes.channels : []);
      setChannelLimit(sameOrg ? bRes?.max : undefined);
      const nextThreshold = sameOrg ? aRes?.low_balance_alert_usd : null;
      setSavedThreshold(nextThreshold == null ? undefined : String(nextThreshold));
      setThreshold(nextThreshold == null ? null : String(nextThreshold));
    } finally {
      if (loadVersion.current === version) setLoading(false);
    }
  };

  useEffect(() => {
    if (scopeAbort.current.signal.aborted) scopeAbort.current = new AbortController();
    void loadAll();
    return () => {
      loadVersion.current++;
      switchRequest.current?.abort();
      scopeAbort.current.abort();
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [user?.org_id]);

  function refreshPermissions() {
    setMemberModalOpen(false);
    setByokModalOpen(false);
    setNotificationBusy(false);
    setJoinSettings(null);
    setSentInvitations([]);
    void loadAll();
  }

  const handleSwitchOrg = async (orgId: number) => {
    if (blocked || writing || !orgId || orgId === Number(user?.org_id) || switchRequest.current) return;
    const controller = new AbortController();
    switchRequest.current = controller;
    setActiveSwitch(orgId);
    try {
      const { user: nextUser, token } = await switchOrganization(orgId, controller.signal);
      if (controller.signal.aborted) return;
      if (teamScope(useAuthStore.getState().user) !== teamScope(user) || !switchConfirmed(user, orgId, nextUser)) {
        throw new Error('Unexpected organization');
      }
      setAuth(nextUser, token);
      message.success(t('team.org_switched'));
    } catch (err) {
      if (!controller.signal.aborted) {
        message.error(teamErrorText(i18n.language, accountError(err, ''), t('common.action_failed')));
      }
    } finally {
      switchRequest.current = null;
      if (!controller.signal.aborted) setActiveSwitch(null);
    }
  };

  const onCreateOrg = (values: { name: string }) => run('create-org', async () => {
    const created = await teamWrite<{ org_id: number }>(scopeAbort.current.signal, 'post', '/orgs', { name: values.name.trim() });
    if (!created?.org_id) throw new Error('Missing organization');
    notifyMembershipChanged();
    message.success(t('team.org_created'));
    setOrgModalOpen(false);
    orgForm.resetFields();
    await loadAll();
  });

  const onJoin = (request: { join_code: string } | { org_id: number }) => run('join', async () => {
    const joined = await teamWrite<{ org_id: number; role: string; name: string }>(scopeAbort.current.signal, 'post', '/orgs/join', request);
    if (!joined?.org_id || !joined.role || ('org_id' in request && joined.org_id !== request.org_id)) {
      throw new Error('Invalid team membership');
    }
    notifyMembershipChanged();
    message.success(t('team.joined_as', { name: joined.name, role: roleLabels[normalizeUnifiedRole(joined.role)] }));
    setJoinModalOpen(false);
    joinForm.resetFields();
    await loadAll();
  });

  const onSaveJoinSettings = (regenerateCode = false) => run('join-settings', async () => {
    if (!canManageOrg || !isTeamOrg || !joinSettings?.can_manage) return;
    const payload = joinSettingsRequest(joinSettings, joinSettingsForm.getFieldsValue(), regenerateCode);
    const updated = await teamWrite<TeamJoinSettings>(scopeAbort.current.signal, 'put', '/org/join-settings', payload);
    if (!joinChangeConfirmed(joinSettings, payload, updated)) throw new Error('Unexpected join settings');
    setJoinSettings(updated);
    if (!regenerateCode) joinSettingsForm.setFieldsValue(updated);
    message.success(regenerateCode ? t('team.code_reset') : t('team.settings_saved'));
  });

  const onAddMember = (values: { email: string; role: string }) => run('invite', async () => {
    if (!canManageOrg) throw new Error('superadmin or admin role required');
    if (!canInviteRole(myOrgRole, values.role)) throw new Error('only a superadmin can grant the admin role');
    const invite = await teamWrite<{ invitation_id: number; status: string }>(scopeAbort.current.signal, 'post',
      '/org/members', { email: values.email.trim(), role: values.role },
    );
    if (!invite?.invitation_id || invite.status !== 'pending') throw new Error('Missing invitation');
    message.success(t('team.invite_sent'));
    setMemberModalOpen(false);
    memberForm.resetFields();
    await loadAll();
  });

  const onCreateByok = (values: ByokValues) => run('create-channel', async () => {
    if (!canManageOrg) throw new Error('superadmin or admin role required');
    if (channelLimit == null) throw new Error('Missing channel limit');
    if (byoks.length >= channelLimit) throw new Error('byok channel limit reached');
    const channel = await teamWrite<{ id: number }>(scopeAbort.current.signal, 'post', '/org/byok-channels', byokPayload(values));
    if (!channel?.id) throw new Error('Missing channel');
    message.success(t('team.byok_created'));
    setByokModalOpen(false);
    byokForm.resetFields();
    await loadAll();
  });

  const onSaveAlert = (values: { low_balance_alert_usd?: string | null }) => run('balance-alert', async () => {
    if (!canManageOrg || !balanceAlertChanged(savedThreshold, values.low_balance_alert_usd)) return;
    const updated = await teamWrite<{ low_balance_alert_usd: string }>(scopeAbort.current.signal, 'put',
      '/org/balance-alert', balanceAlertPayload(values.low_balance_alert_usd),
    );
    if (updated?.low_balance_alert_usd == null) throw new Error('Missing balance threshold');
    setSavedThreshold(String(updated.low_balance_alert_usd));
    setThreshold(String(updated.low_balance_alert_usd));
    message.success(t('team.alert_saved'));
  });

  const respondToInvite = (invite: { id: number; org_name: string }, action: 'accept' | 'decline') =>
    run(`invitation-${invite.id}`, async () => {
      const result = await teamWrite<{ accepted?: number; declined?: number }>(scopeAbort.current.signal, 'post', `/invitations/${invite.id}/${action}`);
      if (action === 'accept') {
        if (result?.accepted !== invite.id) throw new Error('Invitation not accepted');
        notifyMembershipChanged();
        message.success(t('team.joined_team', { name: invite.org_name }));
      } else {
        if (result?.declined !== invite.id) throw new Error('Invitation not declined');
        message.info(t('team.declined'));
      }
      await loadAll();
    });

  const removeItem = (type: 'members' | 'byok-channels' | 'invitations', id: number) =>
    run(`remove-${type}-${id}`, async () => {
      if (!canManageOrg) throw new Error('superadmin or admin role required');
      if (type === 'members' && !canRemoveMember(myOrgRole, members.find(row => row.user_id === id)?.role)) {
        throw new Error('cannot remove a superadmin or a peer admin');
      }
      const result = await teamWrite<Record<string, unknown>>(scopeAbort.current.signal, 'delete', `/org/${type}/${id}`);
      if (!removalConfirmed(type, id, result)) throw new Error('Unexpected deletion');
      await loadAll();
    });

  const inviteRoleOptions = [
    { value: 'user', label: roleLabels.user },
    { value: 'support', label: roleLabels.support },
    ...(canInviteRole(myOrgRole, 'admin') ? [{ value: 'admin', label: roleLabels.admin }] : []),
  ];

  const myOrgIds = useMemo(() => new Set(orgs.map((o) => Number(o.org_id ?? o.id))), [orgs]);

  const confirmationLabels = { okText: t('common.confirm'), cancelText: t('common.cancel') };
  const dialogProps = (form: string, pending: boolean) => ({
    ...confirmationLabels,
    className: 'team-dialog',
    destroyOnHidden: true,
    closable: !pending,
    keyboard: !pending,
    confirmLoading: pending,
    cancelButtonProps: { disabled: pending },
    okButtonProps: { form, htmlType: 'submit' as const },
  });

  const tabLabel = (full: string, short: string, icon?: React.ReactNode) => compact ? (
    <span title={full}><span aria-hidden="true">{short}</span><span className="team-sr">{full}</span></span>
  ) : <span>{icon} {full}</span>;

  const copyJoin = async (asLink: boolean) => {
    if (!canManageOrg || !joinSettings?.allow_join || !joinSettings.join_code) return;
    const code = joinSettings.join_code;
    const text = asLink ? `${window.location.origin}/register?team_code=${encodeURIComponent(code)}` : code;
    const copied = await copyToClipboard(text);
    if (scopeAbort.current.signal.aborted) return;
    if (copied) message.success(t(asLink ? 'team.copied_link' : 'team.copied_code'));
    else message.error(team.copyFailed);
  };

  return (
    <div className="team-console">
      {loadError && (
        <Alert type="warning" title={t('common.fetch_failed')}
          action={<Button loading={loading} onClick={() => void loadAll()}>{t('common.try_again')}</Button>} />
      )}
      {invitations.length > 0 && (
        <Alert
          type="info"
          showIcon
          title={t('team.pending_invites', { count: invitations.length })}
          description={
            <List
              size="small"
              dataSource={invitations}
              renderItem={(inv: any) => (
                <List.Item
                  style={isMobile ? { flexDirection: 'column', alignItems: 'flex-start', gap: 8 } : undefined}
                  actions={[
                    <Button
                      key="accept"
                      type="primary"
                      size="small"
                      icon={<CheckOutlined />}
                      disabled={blocked || writing}
                      onClick={() => void respondToInvite(inv, 'accept')}
                    >
                      {t('team.accept')}
                    </Button>,
                    <Button
                      key="decline"
                      size="small"
                      danger
                      icon={<CloseOutlined />}
                      disabled={blocked || writing}
                      onClick={() => void respondToInvite(inv, 'decline')}
                    >
                      {t('team.decline')}
                    </Button>,
                  ]}
                >
                  <Space wrap>
                    <Typography.Text strong>{inv.org_name}</Typography.Text>
                    {roleTag(inv.role)}
                    <Typography.Text type="secondary">{t('team.invited_by', { email: inv.inviter_email })}</Typography.Text>
                  </Space>
                </List.Item>
              )}
            />
          }
        />
      )}

      <Card className="team-shell"
        title={
          <div className="team-heading">
            <h1>{t('menu.team')}</h1>
            {currentOrg && <span>{t('team.current_org', { name: currentOrg.name, role: roleLabels[myOrgRole] })}</span>}
          </div>
        }
      >
        <Tabs
          className="team-tabs"
          tabBarGutter={compact ? 0 : undefined}
          activeKey={activeTab}
          onChange={next => {
            if (writing || activeSwitch !== null) return;
            if (activeTab === 'alert') setThreshold(savedThreshold ?? null);
            setActiveTab(next);
          }}
          items={[
            {
              key: 'members',
              label: tabLabel(t('team.members'), team.members),
              disabled: activeTab !== 'members' && (writing || activeSwitch !== null),
              children: (
                <Space direction="vertical" size={16} style={{ width: '100%' }}>
                  <div className="team-actions">
                    {canManageOrg && (
                      <Button type="primary" icon={!compact && <PlusOutlined />} disabled={blocked || writing}
                        aria-label={t('team.invite_member')} onClick={() => setMemberModalOpen(true)}>
                        {compact ? team.invite : t('team.invite_member')}
                      </Button>
                    )}
                    <Button icon={!compact && <PlusOutlined />} disabled={blocked || writing}
                      aria-label={t('team.create_org')} onClick={() => setOrgModalOpen(true)}>
                      {compact ? team.create : t('team.create_org')}
                    </Button>
                    <Button icon={!compact && <LoginOutlined />} disabled={blocked || writing}
                      aria-label={t('team.join_org')} onClick={() => setJoinModalOpen(true)}>
                      {compact ? team.join : t('team.join_org')}
                    </Button>
                  </div>

                  {isMobile ? (
                    <MobileCardList
                      loading={loading}
                      rowKey="user_id"
                      dataSource={members}
                      pagination={false}
                      renderCard={(row: any) => {
                        const canRemove = canManageOrg && canRemoveMember(myOrgRole, row.role);
                        return (
                          <article className="team-member">
                            <strong className="team-email">{row.email}</strong>
                            <div className="team-member-meta">
                              <span>{t('team.user_id')} {row.user_id}</span>
                              {roleTag(row.role)}
                            </div>
                            {canRemove && (
                              <CardActions>
                                <Popconfirm {...confirmationLabels}
                                  title={t('team.confirm_remove')}
                                  onConfirm={() => removeItem('members', row.user_id)}
                                >
                                  <Button size="small" danger disabled={blocked || writing} icon={<DeleteOutlined />}>
                                    {t('team.remove')}
                                  </Button>
                                </Popconfirm>
                              </CardActions>
                            )}
                          </article>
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
                        { title: t('team.user_id'), dataIndex: 'user_id', width: 130 },
                        { title: t('auth.email'), dataIndex: 'email' },
                        {
                          title: t('common.role'),
                          dataIndex: 'role',
                          width: 210,
                          render: roleTag,
                        },
                        {
                          title: t('common.actions'),
                          width: 100,
                          render: (_: unknown, row: any) => {
                            const canRemove = canManageOrg && canRemoveMember(myOrgRole, row.role);
                            return canRemove ? (
                              <Popconfirm {...confirmationLabels}
                                title={t('team.confirm_remove')}
                                onConfirm={() => removeItem('members', row.user_id)}
                              >
                                <Button size="small" danger disabled={blocked || writing} aria-label={t('team.remove')} icon={<DeleteOutlined />} />
                              </Popconfirm>
                            ) : null;
                          },
                        },
                      ]}
                    />
                  )}

                  {canManageOrg && sentInvitations.length > 0 && (
                    <List
                      size="small"
                      header={`${team.sent} · ${sentInvitations.length}`}
                      dataSource={sentInvitations}
                      renderItem={invite => (
                        <List.Item style={{ flexWrap: 'wrap', gap: 8 }}>
                          <div className="team-invited"><span className="team-email">{invite.email}</span>{roleTag(invite.role)}</div>
                          <Popconfirm {...confirmationLabels} title={copy.revokeConfirm} onConfirm={() => removeItem('invitations', invite.id)}>
                            <Button size="small" danger disabled={blocked || writing}>{copy.revoke}</Button>
                          </Popconfirm>
                        </List.Item>
                      )}
                    />
                  )}

                  {isTeamOrg && canManageOrg && joinSettings?.can_manage && (
                    <section className="team-join-settings" aria-labelledby="team-join-title">
                      <h3 id="team-join-title">{t('team.join_settings')}</h3>
                      <Form form={joinSettingsForm} layout="vertical" disabled={blocked || writing}
                        initialValues={joinSettings} onFinish={() => onSaveJoinSettings()}>
                        <div className="team-join-controls">
                          <Form.Item name="allow_join" label={t('team.allow_join')} valuePropName="checked">
                            <Switch aria-label={t('team.allow_join')} onChange={enabled => {
                              if (!enabled) joinSettingsForm.setFieldValue('join_public', false);
                            }} />
                          </Form.Item>
                          <Form.Item name="join_public" label={t('team.join_public')} valuePropName="checked">
                            <Switch aria-label={t('team.join_public')} disabled={!allowJoin || blocked || writing} />
                          </Form.Item>
                          <Form.Item name="join_default_role" label={t('team.default_role')}>
                            <Select options={[
                              { value: 'user', label: roleLabels.user },
                              { value: 'support', label: roleLabels.support },
                            ]} />
                          </Form.Item>
                        </div>
                        <Button type="primary" loading={savingJoin} htmlType="submit">{t('team.save_join')}</Button>
                        {joinSettings.allow_join && joinSettings.join_code && (
                          <div className="team-code">
                            <div>{t('team.code_label')} <code>{joinSettings.join_code}</code></div>
                            <Space wrap>
                              <Button icon={<CopyOutlined />} onClick={() => void copyJoin(false)}>{t('team.copy_code')}</Button>
                              <Button icon={<CopyOutlined />} onClick={() => void copyJoin(true)}>{t('team.copy_link')}</Button>
                              <Popconfirm {...confirmationLabels} title={t('team.confirm_reset')} onConfirm={() => onSaveJoinSettings(true)}>
                                <Button icon={<ReloadOutlined />} loading={savingJoin}>{t('team.reset_code')}</Button>
                              </Popconfirm>
                            </Space>
                          </div>
                        )}
                      </Form>
                    </section>
                  )}

                  <Divider style={{ margin: '8px 0' }} />
                  <Typography.Title level={5} style={{ margin: 0 }}>
                    {t('team.my_orgs')}
                  </Typography.Title>
                  <div className="team-orgs">
                    {orgs.map(o => {
                      const oid = Number(o.org_id ?? o.id);
                      const active = oid === Number(user?.org_id);
                      return (
                        <article key={oid} className="team-org" aria-current={active ? 'true' : undefined}>
                          <div>
                            <strong>{o.name}</strong>
                            <span>{t(Number(o.kind) === 1 ? 'team.kind_team' : 'team.kind_personal')} · {roleLabels[normalizeUnifiedRole(o.role)]}</span>
                          </div>
                          {active ? <span className="team-current">{t('team.current')}</span> : (
                            <Button icon={<SwapOutlined />} loading={activeSwitch === oid}
                              disabled={blocked || writing} onClick={() => void handleSwitchOrg(oid)}>
                              {t('team.switch_org')}
                            </Button>
                          )}
                        </article>
                      );
                    })}
                  </div>
                </Space>
              ),
            },
            {
              key: 'byok',
              label: tabLabel(t('team.byok_private'), 'BYOK', <CloudOutlined />),
              disabled: activeTab !== 'byok' && (writing || activeSwitch !== null),
              children: (
                <Space direction="vertical" size={12} style={{ width: '100%' }}>
                  {canManageOrg ? (
                    <Space wrap>
                      <Button type="primary" icon={<PlusOutlined />} onClick={() => setByokModalOpen(true)}
                        disabled={blocked || writing || channelLimit == null || byoks.length >= channelLimit}>
                        {t('team.add_byok')}
                      </Button>
                      {channelLimit != null && <Typography.Text type="secondary">{byoks.length} / {channelLimit}</Typography.Text>}
                    </Space>
                  ) : (
                    joinSettings && <Typography.Text type="secondary">{t('team.byok_permission')}</Typography.Text>
                  )}
                  {isMobile ? (
                    <MobileCardList
                      loading={loading}
                      rowKey="id"
                      dataSource={byoks}
                      renderCard={(row: any) => (
                        <MobileCard
                          title={row.name}
                          extra={channelStatus(row.status, row)}
                        >
                          <CardRow label={t('team.provider')}>
                            <Tag style={{ margin: 0 }}>{providerName(row.provider)}</Tag>
                          </CardRow>
                          <CardRow label={t('team.base_url')}>
                            <span style={{ wordBreak: 'break-all' }}>{row.base_url || '-'}</span>
                          </CardRow>
                          <CardRow label={t('team.model_list')}>
                            <span style={{ wordBreak: 'break-all' }}>
                              {modelList(row.models)}
                            </span>
                          </CardRow>
                          {canManageOrg && (
                            <CardActions>
                              <Popconfirm {...confirmationLabels}
                                title={t('team.confirm_delete_channel')}
                                onConfirm={() => removeItem('byok-channels', row.id)}
                              >
                                <Button size="small" danger disabled={blocked || writing} icon={<DeleteOutlined />}>
                                  {t('common.delete')}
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
                        { title: t('common.name'), dataIndex: 'name' },
                        { title: t('team.provider'), dataIndex: 'provider', render: (v: string) => <Tag>{providerName(v)}</Tag> },
                        { title: t('team.base_url'), dataIndex: 'base_url', ellipsis: true },
                        {
                          title: t('team.model_list'),
                          dataIndex: 'models',
                          ellipsis: true,
                          render: modelList,
                        },
                        {
                          title: t('common.status'),
                          dataIndex: 'status',
                          render: channelStatus,
                        },
                        ...(canManageOrg
                          ? [
                              {
                                title: t('common.actions'),
                                width: 90,
                                render: (_: unknown, row: any) => (
                                  <Popconfirm {...confirmationLabels}
                                    title={t('team.confirm_delete_channel')}
                                    onConfirm={() => removeItem('byok-channels', row.id)}
                                  >
                                    <Button size="small" danger disabled={blocked || writing} aria-label={t('common.delete')} icon={<DeleteOutlined />} />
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
              label: tabLabel(notices.tab, team.alerts, <BellOutlined />),
              disabled: activeTab !== 'alert' && (writing || activeSwitch !== null),
              children: (
                <div className="team-notices">
                  <section className="team-notice-row" aria-labelledby="team-threshold">
                    <h3 id="team-threshold">{t('team.balance_alert')}</h3>
                    <Form layout="vertical" onFinish={() => onSaveAlert({ low_balance_alert_usd: threshold })}>
                      <Form.Item htmlFor="team-low-balance" label={notices.threshold} extra={notices.thresholdHint}>
                        <InputNumber id="team-low-balance" stringMode min="0" step="1" value={threshold}
                          onChange={value => setThreshold(value)} size={isMobile ? 'large' : 'middle'}
                          style={{ width: '100%', maxWidth: isMobile ? '100%' : 300 }}
                          disabled={!canManageOrg || blocked || savedThreshold == null || busy.has('balance-alert')} />
                      </Form.Item>
                      {canManageOrg ? (
                        <Button type="primary" disabled={!thresholdChanged || blocked} loading={busy.has('balance-alert')} htmlType="submit">
                          {t('common.save')}
                        </Button>
                      ) : (
                        <Typography.Text type="secondary">{t('team.alert_permission')}</Typography.Text>
                      )}
                    </Form>
                  </section>
                  <section className="team-notice-row" aria-labelledby="team-notifications">
                    <h3 id="team-notifications">{notices.subscriptions}</h3>
                    {activeTab === 'alert' && joinSettings && (
                      <TeamNotificationPanel key={canManageOrg ? 'edit' : 'view'} canManage={canManageOrg}
                        saving={notificationBusy} onSavingChange={setNotificationBusy} onAccessLost={refreshPermissions} />
                    )}
                  </section>
                </div>
              ),
            },
          ]}
        />
      </Card>

      <Modal {...dialogProps('create-org', busy.has('create-org'))} title={t('team.create_org')} open={orgModalOpen}
        onCancel={() => { if (!busy.has('create-org')) { setOrgModalOpen(false); orgForm.resetFields(); } }}>
        <Form name="create-org" clearOnDestroy form={orgForm} layout="vertical" disabled={busy.has('create-org')} onFinish={onCreateOrg}>
          <Form.Item name="name" label={t('team.org_name')} rules={[{ required: true, whitespace: true, message: team.nameRequired }]}>
            <Input autoFocus autoComplete="off" maxLength={64} placeholder={t('team.name_hint')} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal {...dialogProps('join-team', joining)}
        title={t('team.join_org')}
        open={joinModalOpen}
        onCancel={() => { if (!joining) { setJoinModalOpen(false); joinForm.resetFields(); } }}
        footer={null}
      >
        <Space direction="vertical" size={16} style={{ width: '100%' }}>
          <Form name="join-team" clearOnDestroy form={joinForm} layout={isMobile ? 'vertical' : 'inline'} disabled={joining} onFinish={({ join_code }) => onJoin({ join_code: join_code.trim() })} style={{ width: '100%' }}>
            <Form.Item
              name="join_code"
              rules={[{ required: true, whitespace: true, message: t('team.code_required') }]}
              style={isMobile ? { width: '100%', marginBottom: 8 } : { flex: 1 }}
            >
              <Input autoFocus aria-label={t('team.code_label')} autoComplete="off" placeholder={t('team.code_hint')} />
            </Form.Item>
            <Form.Item style={{ marginInlineEnd: 0, marginBottom: 0 }}>
              <Button type="primary" htmlType="submit" loading={joining} block={isMobile}>
                {t('team.join_code')}
              </Button>
            </Form.Item>
          </Form>

          <Divider style={{ margin: '4px 0' }}>{t('team.public_teams')}</Divider>
          <List
            size="small"
            locale={{ emptyText: t(publicTeams ? 'team.no_public_teams' : 'common.fetch_failed') }}
            dataSource={publicTeams ?? []}
            renderItem={(team: any) => {
              const joined = myOrgIds.has(Number(team.org_id));
              const role = roleLabels[normalizeUnifiedRole(team.join_default_role)];
              return (
                <List.Item
                  actions={[
                    joined ? (
                      <Tag key="joined" color="green">
                        {t('team.joined')}
                      </Tag>
                    ) : (
                      <Button
                        key="join"
                        size="small"
                        type="primary"
                        loading={joining}
                        onClick={() => void onJoin({ org_id: Number(team.org_id) })}
                      >
                        {t('team.join_now')}
                      </Button>
                    ),
                  ]}
                >
                  <List.Item.Meta
                    title={team.name}
                    description={t('team.public_info', {
                      members: team.max_members > 0 ? `${team.member_count}/${team.max_members}` : team.member_count,
                      role,
                    })}
                  />
                </List.Item>
              );
            }}
          />
        </Space>
      </Modal>

      <Modal {...dialogProps('invite-member', busy.has('invite'))} title={t('team.invite_member')} open={memberModalOpen && canManageOrg}
        onCancel={() => { if (!busy.has('invite')) { setMemberModalOpen(false); memberForm.resetFields(); } }}>
        <Form name="invite-member" clearOnDestroy form={memberForm} layout="vertical" initialValues={{ role: 'user' }} disabled={busy.has('invite')} onFinish={onAddMember}>
          <Form.Item name="email" label={t('auth.email')} rules={[{
            required: true, type: 'email', transform: value => value?.trim(), message: team.email,
          }]}>
            <Input autoFocus autoComplete="off" inputMode="email" />
          </Form.Item>
          <Form.Item name="role" label={t('common.role')}>
            <Select options={inviteRoleOptions} />
          </Form.Item>
        </Form>
      </Modal>

      <Modal {...dialogProps('create-byok', creatingChannel)} title={t('team.add_byok')} open={byokModalOpen && canManageOrg}
        onCancel={() => { if (!creatingChannel) { setByokModalOpen(false); byokForm.resetFields(); } }}
      >
        <Form name="create-byok" clearOnDestroy form={byokForm} layout="vertical" initialValues={{ provider: 'openai' }}
          onFinish={onCreateByok} disabled={creatingChannel}
          onValuesChange={changed => {
            const fields = byokFieldsToClear(changed);
            if (fields.length) byokForm.resetFields(fields);
          }}>
          <Form.Item name="provider" label={t('team.provider')} rules={[{ required: true }]}>
            <Select showSearch optionFilterProp="label"
              options={Object.entries(byokProviders).map(([value, label]) => ({ value, label }))} />
          </Form.Item>
          <Form.Item name="name" label={t('team.channel_name')} rules={[{ required: true, whitespace: true, message: t('channels.channel_name_required') }]}>
            <Input autoComplete="off" />
          </Form.Item>
          <Form.Item name="base_url" label={t('team.base_url')} dependencies={['provider']} rules={[
            ({ getFieldValue }) => ({ required: getFieldValue('provider') === 'azure', whitespace: true, message: team.baseURL }),
            { type: 'url', pattern: /^https:\/\//i, message: team.baseURL },
          ]}>
            <Input placeholder="https://" />
          </Form.Item>
          <Form.Item name="api_key" label={t('team.api_key')} rules={[{ required: true, whitespace: true, message: team.keyRequired }]}>
            <Input.Password autoComplete="new-password" />
          </Form.Item>
          <Form.Item name="models" label={t('team.models')} rules={[
            { type: 'array', required: true, min: 1, transform: byokModels, message: team.models },
          ]}>
            <Input autoComplete="off" placeholder={team.models} />
          </Form.Item>
        </Form>
      </Modal>
    </div>
  );
};

export default TeamByokPage;
