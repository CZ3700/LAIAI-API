import useAuthStore, { currentRequestToken } from '../store/auth';
import { installSessionGuard } from './requestSession';
import { preferences } from './preferences';
import axios, { type AxiosInstance } from 'axios';
import { message } from 'antd';
import i18n from 'i18next';
import { resolveTimedisplay } from './timedisplay';
import { isAwaitingFreshSetup } from './freshSetup';

declare module 'axios' {
  interface AxiosRequestConfig {
    handleConflictInline?: boolean;
    handleErrorInline?: boolean;
  }
}

message.config({ maxCount: 3 });

function resolveAuthRedirectPath(): string | null {
  const pathname = window.location.pathname;
  const adminPath = preferences.getItem('laiai_admin_path') || 'admin';
  const adminBase = `/${adminPath}`;
  const isAdminLogin = pathname === adminBase || pathname === `${adminBase}/`;
  const isUserAuthPage =
    pathname === '/login' ||
    pathname.startsWith('/login/') ||
    pathname === '/register' ||
    pathname === '/oauth' ||
    pathname === '/forgot-password';

  if (isAdminLogin || isUserAuthPage) return null;

  const isAdminArea = pathname === adminBase || pathname.startsWith(`${adminBase}/`);
  return isAdminArea ? adminBase : '/login';
}

function attachInterceptors(instance: AxiosInstance) {
  installSessionGuard(instance, currentRequestToken);
  instance.interceptors.request.use(
    (config) => {
      try {
        config.headers['x-timezone'] = resolveTimedisplay();
      } catch {
        // ignore timezone read error
      }
      return config;
    },
    (error) => { throw error; },
    { synchronous: true },
  );

  instance.interceptors.response.use(
    (response) => response.data,
    (error) => {
      const { response, config } = error;
      if (
        axios.isCancel(error) ||
        error?.code === 'ERR_CANCELED' ||
        error?.name === 'CanceledError' ||
        error?.message === 'canceled' ||
        error?.message === 'Request aborted'
      ) {
        return Promise.reject(error);
      }

      if ((config as any)?.skipErrorHandler ||
      (config?.handleErrorInline && response?.status !== 401) ||
      (config?.handleConflictInline && response?.status === 409)) {
        return Promise.reject(error);
      }

      if (response) {
        const { status, data } = response;
        const serverMsg =
          data?.error?.message ||
          data?.message ||
          (typeof data?.error === 'string' ? data.error : undefined) ||
          (typeof data === 'string' && !data.trimStart().startsWith('<') ? data : undefined);

        if (status === 429) {
          message.warning({
            content: serverMsg || i18n.t('common.rate_limit_wait'),
            key: 'global-rate-limit-warning',
            duration: 3,
          });
          return Promise.reject(error);
        }

        if (status === 401) {
          if (isAwaitingFreshSetup()) {
            return Promise.reject(error);
          }
          const hadToken = !!currentRequestToken();
          if (hadToken) {
            useAuthStore.getState().logout();
          }
          const redirectTo = resolveAuthRedirectPath();
          if (redirectTo) {
            if (hadToken) {
              message.error(i18n.t('common.session_expired'));
            }
            window.location.href = redirectTo;
          } else if (serverMsg && serverMsg !== 'Authentication required') {
            message.error(serverMsg);
          }
          return Promise.reject(error);
        }

        if (serverMsg === 'upstream settings changed, reload the channel') {
          message.error(i18n.t('ui_channels.target_changed'));
        } else {
          message.error(serverMsg === 'model target changed' ? i18n.t('models.target_changed') : serverMsg || i18n.t('common.request_failed'));
        }
      } else {
        message.error({ key: 'global-network-error', content: i18n.t('common.network_error') });
      }
      return Promise.reject(error);
    },
  );
}

const request = axios.create({
  baseURL: import.meta.env.VITE_API_BASE || '/api/v1',
  timeout: 120000,
});
attachInterceptors(request);

/** 直连 laiai 原生 /api/* 端点（渠道、账户、钱包、账本、充值、系统设置、用户/组织等） */
export const coreApi = axios.create({
  baseURL: '/api',
  timeout: 120000,
});
attachInterceptors(coreApi);

export default request;
