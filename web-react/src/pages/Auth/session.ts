import request, { coreApi } from '../../utils/request';
import { SKIP_ERR } from '../../utils/apiErr';
import type { User } from '../../types';
import { loginStep, type LoginResponse } from './accountApi';

export async function loadLoginUser(token: string, signal?: AbortSignal) {
  const result = await request.get<unknown, { user?: User }>('/console/bootstrap', {
    ...SKIP_ERR, signal, headers: { Authorization: `Bearer ${token}` },
  });
  return result?.user;
}

// Keep the active organization intact until bootstrap has returned the new
// identity. Callers commit user and token together using setAuth.
export async function switchOrganization(orgId: number, signal?: AbortSignal) {
  const result = await coreApi.post<unknown, LoginResponse>('/auth/switch', { org_id: orgId }, { ...SKIP_ERR, signal });
  const next = await loginStep({ token: result.token || result.access_token, org_id: orgId },
    token => loadLoginUser(token, signal));
  if (next.kind !== 'session') throw new Error('Organization switch failed');
  return { user: next.user, token: next.token };
}
