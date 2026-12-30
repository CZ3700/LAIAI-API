import type { ReactElement } from 'react';
import type { TFunction } from 'i18next';
import {
  Activity, Boxes, ChartNoAxesCombined, ChartPie, CircleDollarSign,
  CircleUserRound, Cloud, CreditCard, Database, FileText, Film, Gift, Headset,
  Image, Info, KeyRound, LayoutDashboard, ListFilter, Mail, Megaphone, Palette, RadioTower,
  Receipt, ScrollText, Settings2, ShieldCheck, SlidersHorizontal, Users, Wallet, Waypoints,
} from 'lucide-react';

type Page = { key: string; icon: ReactElement; label: string };
type Section = { key: string; label: string; type?: 'group'; icon?: ReactElement; children: Page[] };
export type Destination = Page & { section?: string; parent?: string; keywords?: string };

// 侧栏、当前位置和快捷搜索共用按角色过滤后的菜单，避免出现无权限的搜索结果。
export function consoleMenu(
  t: TFunction,
  adminBase: string,
  supportOnly: boolean,
  superAdmin: boolean,
): (Page | Section)[] {
  if (!adminBase) {
    return [
      { key: '/dashboard', icon: <LayoutDashboard />, label: t('menu.dashboard', '概览') },
      { key: '/playground-2026/home', icon: <Palette />, label: t('menu.playground_2026', '创作中心') },
      { key: '/apikeys', icon: <KeyRound />, label: t('menu.apikeys', 'API 令牌') },
      {
        key: 'usage',
        type: 'group',
        label: t('menu.usage_group', '日志与任务'),
        children: [
          { key: '/logs', icon: <ScrollText />, label: t('menu.logs', '调用日志') },
          { key: '/task-logs', icon: <Film />, label: t('menu.task_logs', '异步任务') },
          { key: '/ark-video-monitor', icon: <Activity />, label: t('menu.ark_video_monitor', '方舟视频监控') },
          { key: '/tickets', icon: <Headset />, label: t(['menu.tickets', 'header.tickets'], '客服工单') },
        ],
      },
      {
        key: 'billing',
        type: 'group',
        label: t('menu.billing_group', '账务与组织'),
        children: [
          { key: '/wallet', icon: <Wallet />, label: t('menu.wallet', '钱包与资金明细') },
          { key: '/team', icon: <Users />, label: t('menu.team', '团队与 BYOK') },
          { key: '/profile', icon: <CircleUserRound />, label: t('menu.profile', '个人设置') },
        ],
      },
    ];
  }

  const support = [
    { key: `${adminBase}/tickets`, icon: <Headset />, label: t(['menu.tickets', 'header.tickets'], '客服工单') },
    { key: `${adminBase}/logs`, icon: <ScrollText />, label: t('menu.admin_logs', '日志记录') },
    { key: `${adminBase}/task-logs`, icon: <Film />, label: t('menu.admin_task_logs', '任务列表') },
  ];
  if (supportOnly) return support;

  return [
    { key: `${adminBase}/dashboard`, icon: <LayoutDashboard />, label: t('menu.admin_dashboard', '系统概览') },
    { key: `${adminBase}/apikeys`, icon: <KeyRound />, label: t('menu.tokens', '令牌管理') },
    ...support,
    {
      key: 'channels',
      icon: <RadioTower />,
      label: t('menu.channel_management', '渠道管理'),
      children: [
        { key: `${adminBase}/channels`, icon: <Cloud />, label: t('menu.channel_list', '渠道列表') },
        { key: `${adminBase}/channel-configs`, icon: <SlidersHorizontal />, label: t('menu.channel_configs', '渠道配置') },
        ...(superAdmin ? [{ key: `${adminBase}/payment-channels`, icon: <CreditCard />, label: t('admin.payment_channels', '支付通道') }] : []),
        { key: `${adminBase}/ark-monitor`, icon: <Activity />, label: t('menu.ark_monitor', '火山方舟监控') },
        { key: `${adminBase}/volc-assets`, icon: <Image />, label: t('menu.volc_assets', '火山素材转换') },
      ],
    },
    {
      key: 'models',
      icon: <Boxes />,
      label: t('menu.model_management', '模型管理'),
      children: [
        { key: `${adminBase}/models`, icon: <Boxes />, label: t('menu.model_list', '模型列表') },
        { key: `${adminBase}/billing-rules`, icon: <CircleDollarSign />, label: t('menu.billing_rules', '计费规则') },
        { key: `${adminBase}/forward-rules`, icon: <Waypoints />, label: t('menu.forward_rules', '转发规则') },
      ],
    },
    {
      key: 'marketing',
      icon: <Megaphone />,
      label: t('menu.marketing_group', '营销通知'),
      children: [
        { key: `${adminBase}/marketing/announcements`, icon: <Megaphone />, label: t('menu.announcements', '系统公告') },
        { key: `${adminBase}/marketing/redemptions`, icon: <Gift />, label: t('menu.redemptions', '兑换券管理') },
      ],
    },
    {
      key: 'users',
      icon: <Users />,
      label: t('menu.user_management', '用户管理'),
      children: [
        { key: `${adminBase}/users`, icon: <CircleUserRound />, label: t('menu.user_list', '普通用户列表') },
        { key: `${adminBase}/admins`, icon: <ShieldCheck />, label: t('menu.admin_list', '管理员列表') },
        ...(superAdmin ? [{ key: `${adminBase}/group-ratios`, icon: <ListFilter />, label: t('admin.group_ratios', '分组倍率') }] : []),
        { key: `${adminBase}/user-analytics`, icon: <ChartNoAxesCombined />, label: t('menu.user_analytics', '用户数据分析') },
      ],
    },
    {
      key: 'finance',
      icon: <ChartPie />,
      label: t('menu.finance_management', '财务管理'),
      children: [
        { key: `${adminBase}/finance/recharges`, icon: <Wallet />, label: t('menu.recharge_records', '充值与调账记录') },
        { key: `${adminBase}/finance/orders`, icon: <Receipt />, label: t('menu.order_details', '充值订单明细') },
        { key: `${adminBase}/finance/analysis`, icon: <ChartNoAxesCombined />, label: t('menu.finance_analysis', '财务数据分析') },
      ],
    },
    {
      key: 'settings',
      icon: <Settings2 />,
      label: t('menu.site_settings', '站点设置'),
      children: [
        { key: `${adminBase}/settings`, icon: <Settings2 />, label: t('menu.system_settings', '基础与安全设置') },
        { key: `${adminBase}/playground-config`, icon: <Palette />, label: t('menu.playground_config', '创作中心配置') },
        ...(superAdmin ? [{ key: `${adminBase}/message-notification`, icon: <Mail />, label: t('menu.message_notification', '消息通知配置') }] : []),
        ...(superAdmin ? [{ key: `${adminBase}/oauth-settings`, icon: <ShieldCheck />, label: t('menu.oauth_settings', '第三方登录(OAuth)') }] : []),
        { key: `${adminBase}/settings?tab=database`, icon: <Database />, label: t('menu.database_settings', '存储设置') },
        { key: `${adminBase}/docs-manager`, icon: <FileText />, label: t('admin.docs', 'API文档管理') },
        { key: `${adminBase}/audit-logs`, icon: <ScrollText />, label: t('admin.audit_logs', '审计日志') },
        { key: `${adminBase}/about`, icon: <Info />, label: t('menu.about', '关于系统') },
      ],
    },
  ];
}

export function menuPages(items: (Page | Section)[]): Destination[] {
  return items.flatMap((item) => {
    if (!('children' in item)) return [item];
    return item.children.map(page => ({
      ...page,
      section: item.label,
      parent: item.type === 'group' ? undefined : item.key,
    }));
  });
}

export function currentPage(pages: Destination[], pathname: string, search: string, adminBase: string) {
  let path = pathname.replace(/\/$/, '');
  if (path === `${adminBase}/tokens`) path = `${adminBase}/apikeys`;
  if (adminBase && path === `${adminBase}/settings`) {
    const tab = new URLSearchParams(search).get('tab');
    if (tab && ['database', 'storage', 'cleanup'].includes(tab)) path += '?tab=database';
  }
  return pages.find(page => path === page.key) ?? pages.find(page => path.startsWith(`${page.key}/`));
}
