import { coreApi } from '../../utils/request';
import { acceptTeamStatus, readTeamResult } from './teamInteraction';

export async function teamWrite<T>(
  signal: AbortSignal,
  method: 'post' | 'put' | 'patch' | 'delete',
  url: string,
  data?: unknown,
) {
  signal.throwIfAborted();
  const result = await coreApi.request<unknown, T>({ method, url, data, signal, validateStatus: acceptTeamStatus });
  return readTeamResult(result, signal);
}
