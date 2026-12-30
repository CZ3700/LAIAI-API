import { preferences } from './utils/preferences';
import React, { Suspense, lazy, useEffect } from 'react';
import { Navigate, Outlet, Route, Routes, useLocation, useOutletContext } from 'react-router-dom';
import useAuthStore from './store/auth';
import useSettingsStore from './store/settings';
import { PaymentReturn } from './pages/Console/PaymentReturn';
import DashboardLayout from './layouts/DashboardLayout';
import { canAccessAdminConsole, defaultAdminEntryPath, isFullAdminUser, isSuperAdminUser } from './utils/roles';

const Login = lazy(() => import('./pages/Auth/Login'));
const Register = lazy(() => import('./pages/Auth/Register'));
const AdminLogin = lazy(() => import('./pages/Auth/AdminLogin'));
const PortalHome = lazy(() => import('./pages/Portal/PortalHome'));
const PortalPartners = lazy(() => import('./pages/Portal/PortalPartners'));
const PortalAbout = lazy(() => import('./pages/Portal/PortalAbout'));
const PortalContact = lazy(() => import('./pages/Portal/PortalContact'));
const ModelMarketplace = lazy(() => import('./pages/Plugins/ModelMarketplace/ModelMarketplace'));
const RelayAPI = lazy(() => import('./pages/Plugins/DocsApi/RelayAPI'));
const DocsManager = lazy(() => import('./pages/Plugins/DocsApi/DocsManager'));
const Playground2026Shell = lazy(() => import('./pages/Plugins/Playground2026/Playground2026Shell'));

// Shared & User Console Pages
const Dashboard = lazy(() => import('./pages/Dashboard/Dashboard'));
const ModelDistribution30dPage = lazy(() => import('./pages/Dashboard/ModelDistribution30dPage'));
const Tokens = lazy(() => import('./pages/Tokens/Tokens'));
const Logs = lazy(() => import('./pages/Logs/Logs'));
const TaskLogs = lazy(() => import('./pages/Logs/TaskLogs'));
const WalletPage = lazy(() => import('./pages/Console/WalletPage'));
const TeamByokPage = lazy(() => import('./pages/Console/TeamByokPage'));
const ProfilePage = lazy(() => import('./pages/Console/ProfilePage'));
const SupportTicketsPage = lazy(() => import('./pages/Shared/SupportTicketsPage'));

// Admin Console Refactored Pages (tkeapi aligned)
const Channels = lazy(() => import('./pages/Channels/Channels'));
const ChannelConfigs = lazy(() => import('./pages/Channels/ChannelConfigs'));
const ChannelTest = lazy(() => import('./pages/Channels/ChannelTest'));
const ModelChannelsDisplay = lazy(() => import('./pages/Channels/ModelChannelsDisplay'));
const Models = lazy(() => import('./pages/Models/Models'));
const BillingRules = lazy(() => import('./pages/Models/BillingRules'));
const ForwardRules = lazy(() => import('./pages/Models/ForwardRules'));
const RechargeRecords = lazy(() => import('./pages/Finance/RechargeRecords'));
const OrderDetails = lazy(() => import('./pages/Finance/OrderDetails'));
const FinanceDataAnalysis = lazy(() => import('./pages/Finance/FinanceDataAnalysis'));
const Settings = lazy(() => import('./pages/Admin/Settings'));
const PlaygroundConfigPage = lazy(() => import('./pages/Admin/PlaygroundConfigPage'));
const MessageNotification = lazy(() => import('./pages/Admin/MessageNotification'));
const OAuthSettings = lazy(() => import('./pages/Admin/OAuthSettings'));
const SystemAbout = lazy(() => import('./pages/Admin/SystemAbout'));
const Announcements = lazy(() => import('./pages/Admin/Marketing/Announcements'));
const Redemptions = lazy(() => import('./pages/Admin/Marketing/Redemptions'));
const RedemptionGenerate = lazy(() => import('./pages/Admin/Marketing/RedemptionGenerate'));
const UserAnalytics = lazy(() => import('./pages/Admin/UserAnalytics'));

// Retained laiai-specific Admin Modules
const UsersOrgsPage = lazy(() => import('./pages/Admin/UsersOrgsPage'));
const GroupRatiosPage = lazy(() => import('./pages/Admin/GroupRatiosPage'));
const loadFinance = () => import('./pages/Admin/FinanceOpsPages');
const PaymentChannelsPage = lazy(() => loadFinance().then((m) => ({ default: m.PaymentChannelsPage })));
const AuditLogsPage = lazy(() => loadFinance().then((m) => ({ default: m.AuditLogsPage })));
const ArkMonitorPage = lazy(() => import('./pages/Admin/ArkMonitorPage'));
const VolcAssetPage = lazy(() => import('./pages/Admin/VolcAssetPage'));

const Loading = () => (
  <div className="app-loading" role="status" aria-busy="true">
    <span>LAIAI</span>
  </div>
);

const RequireAuth: React.FC<{ children: React.ReactElement; admin?: boolean; adminPath: string }> = ({
  children,
  admin,
  adminPath,
}) => {
  const { token, user } = useAuthStore();
  const location = useLocation();
  if (!token) {
    const from = admin ? location.pathname : location.pathname + location.search + location.hash;
    return <Navigate to={admin ? `/${adminPath}` : '/login'} replace state={{ from }} />;
  }
  if (admin) {
    if (!canAccessAdminConsole(user)) return <Navigate to="/dashboard" replace />;
  }
  return <React.Fragment key={JSON.stringify([user?.id, user?.org_id])}>{children}</React.Fragment>;
};

const RequireFullAdmin: React.FC<{ adminPath: string; superOnly?: boolean }> = ({ adminPath, superOnly }) => {
  const { user } = useAuthStore();
  const context = useOutletContext();
  if (superOnly ? !isSuperAdminUser(user) : !isFullAdminUser(user)) {
    return <Navigate to={defaultAdminEntryPath(adminPath, user)} replace />;
  }
  return <Outlet context={context} />;
};

const App: React.FC = () => {
  const { settings, initialSettingsLoaded, fetchSettings } = useSettingsStore();
  useEffect(() => {
    void fetchSettings();
  }, [fetchSettings]);
  const adminPath = settings?.site?.admin_path || preferences.getItem('laiai_admin_path') || 'admin';
  const a = (el: React.ReactElement) => (
    <RequireAuth admin adminPath={adminPath}>{el}</RequireAuth>
  );

  return (
    <Suspense fallback={<Loading />}>
      <Routes>
        <Route path="/" element={<Navigate to="/home" replace />} />
        <Route path="/login" element={<Login />} />
        <Route path="/oauth" element={<Login />} />
        <Route path="/app" element={<PaymentReturn />} />
        <Route path="/register" element={<Register />} />

        <Route path="/home" element={<PortalHome />} />
        <Route path="/home/partners" element={<PortalPartners />} />
        <Route path="/home/about" element={<PortalAbout />} />
        <Route path="/home/contact" element={<PortalContact />} />
        <Route path="/home/models" element={<ModelMarketplace />} />
        <Route path="/models" element={<ModelMarketplace />} />
        <Route path="/docs" element={<RelayAPI />} />
        <Route path="/docs/:id" element={<RelayAPI />} />
        <Route path="/docs/:category/:id" element={<RelayAPI />} />
        <Route path="/console" element={<Navigate to="/dashboard" replace />} />
        <Route path="/console/*" element={<Navigate to="/dashboard" replace />} />

        {/* 创作中心 2026 统一路由组（共享常驻外壳，切换子模块不卸载不闪屏） */}
        <Route
          path="/playground-2026/*"
          element={
            <RequireAuth adminPath={adminPath}>
              <Playground2026Shell />
            </RequireAuth>
          }
        />

        <Route element={<RequireAuth adminPath={adminPath}><DashboardLayout mode="user" /></RequireAuth>}>
          <Route path="/dashboard" element={<Dashboard />} />
          <Route path="/dashboard/model-distribution" element={<ModelDistribution30dPage />} />
          <Route path="/apikeys" element={<Tokens />} />
          <Route path="/tokens" element={<Tokens />} />
          <Route path="/logs" element={<Logs />} />
          <Route path="/logs/:logType" element={<Logs />} />
          <Route path="/task-logs" element={<TaskLogs />} />
          <Route path="/task-logs/:logType" element={<TaskLogs />} />
          <Route path="/wallet" element={<WalletPage />} />
          <Route path="/team" element={<TeamByokPage />} />
          <Route path="/tickets" element={<SupportTicketsPage mode="user" />} />
          <Route path="/ark-video-monitor" element={<ArkMonitorPage mode="user" />} />
          <Route path="/profile" element={<ProfilePage />} />
        </Route>

        <Route path={`/${adminPath}`} element={<AdminLogin />} />
        <Route element={a(<DashboardLayout mode="admin" />)}>
          <Route path={`/${adminPath}/tickets`} element={<SupportTicketsPage mode="admin" />} />
          <Route path={`/${adminPath}/logs`} element={<Logs />} />
          <Route path={`/${adminPath}/logs/:logType`} element={<Logs />} />
          <Route path={`/${adminPath}/task-logs`} element={<TaskLogs />} />
          <Route path={`/${adminPath}/task-logs/:logType`} element={<TaskLogs />} />

          <Route element={<RequireFullAdmin adminPath={adminPath} />}>
            <Route path={`/${adminPath}/dashboard`} element={<Dashboard basePath={`/${adminPath}`} />} />
            <Route path={`/${adminPath}/dashboard/model-distribution`} element={<ModelDistribution30dPage basePath={`/${adminPath}`} />} />
            <Route path={`/${adminPath}/apikeys`} element={<Tokens />} />
            <Route path={`/${adminPath}/tokens`} element={<Tokens />} />

            <Route path={`/${adminPath}/channels`} element={<Channels />} />
            <Route path={`/${adminPath}/channels/new`} element={<Channels />} />
            <Route path={`/${adminPath}/channels/edit/:id`} element={<Channels />} />
            <Route path={`/${adminPath}/channels/model-display`} element={<ModelChannelsDisplay />} />
            <Route path={`/${adminPath}/channels/:id/analysis`} element={<ChannelTest />} />
            <Route path={`/${adminPath}/channel-configs`} element={<ChannelConfigs />} />
            <Route path={`/${adminPath}/channel-configs/system/:systemKey`} element={<ChannelConfigs />} />
            <Route path={`/${adminPath}/ark-monitor`} element={<ArkMonitorPage mode="admin" />} />
            <Route path={`/${adminPath}/volc-assets`} element={<VolcAssetPage />} />

            <Route path={`/${adminPath}/models`} element={<Models />} />
            <Route path={`/${adminPath}/models/new`} element={<Models />} />
            <Route path={`/${adminPath}/models/edit/:id`} element={<Models />} />
            <Route path={`/${adminPath}/models/library/edit/:id`} element={<Models />} />
            <Route path={`/${adminPath}/billing-rules`} element={<BillingRules />} />
            <Route path={`/${adminPath}/billing-rules/new`} element={<BillingRules />} />
            <Route path={`/${adminPath}/billing-rules/edit/:id`} element={<BillingRules />} />
            <Route path={`/${adminPath}/forward-rules`} element={<ForwardRules />} />
            <Route path={`/${adminPath}/forward-rules/new`} element={<ForwardRules />} />
            <Route path={`/${adminPath}/forward-rules/edit/:id`} element={<ForwardRules />} />

            <Route path={`/${adminPath}/marketing/announcements`} element={<Announcements />} />
            <Route path={`/${adminPath}/marketing/redemptions`} element={<Redemptions />} />
            <Route path={`/${adminPath}/marketing/redemptions/new`} element={<RedemptionGenerate />} />
            <Route path={`/${adminPath}/announcements`} element={<Navigate to={`/${adminPath}/marketing/announcements`} replace />} />

            <Route path={`/${adminPath}/users`} element={<UsersOrgsPage />} />
            <Route path={`/${adminPath}/admins`} element={<UsersOrgsPage />} />
            <Route path={`/${adminPath}/user-analytics`} element={<UserAnalytics />} />

            <Route path={`/${adminPath}/finance/recharges`} element={<RechargeRecords />} />
            <Route path={`/${adminPath}/recharges`} element={<Navigate to={`/${adminPath}/finance/recharges`} replace />} />
            <Route path={`/${adminPath}/finance/orders`} element={<OrderDetails />} />
            <Route path={`/${adminPath}/finance/analysis`} element={<FinanceDataAnalysis />} />

            <Route element={<RequireFullAdmin adminPath={adminPath} superOnly />}>
              <Route path={`/${adminPath}/payment-channels`} element={<PaymentChannelsPage />} />
              <Route path={`/${adminPath}/group-ratios`} element={<GroupRatiosPage />} />
              <Route path={`/${adminPath}/payment-settings`} element={<Navigate to={`/${adminPath}/payment-channels`} replace />} />
              <Route path={`/${adminPath}/message-notification`} element={<MessageNotification />} />
              <Route path={`/${adminPath}/oauth-settings`} element={<OAuthSettings />} />
            </Route>
            <Route path={`/${adminPath}/settings`} element={<Settings />} />
            <Route path={`/${adminPath}/playground-config`} element={<PlaygroundConfigPage />} />
            <Route path={`/${adminPath}/docs-manager`} element={<DocsManager />} />
            <Route path={`/${adminPath}/docs`} element={<Navigate to={`/${adminPath}/docs-manager`} replace />} />
            <Route path={`/${adminPath}/audit-logs`} element={<AuditLogsPage />} />
            <Route path={`/${adminPath}/about`} element={<SystemAbout />} />
          </Route>
        </Route>

        <Route path="*" element={initialSettingsLoaded ? <Navigate to="/home" replace /> : <Loading />} />
      </Routes>
    </Suspense>
  );
};

export default App;
