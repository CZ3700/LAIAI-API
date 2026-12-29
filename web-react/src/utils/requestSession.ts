import axios, { type AxiosInstance } from 'axios';

// Snapshot the caller synchronously, before any organization change. The
// explicit header used to validate a new login is intentionally left intact.
export function installSessionGuard(client: AxiosInstance, readToken: () => string | null) {
  const contexts = new WeakMap<object, string | null>();
  function check(config?: object) {
    if (config && contexts.has(config) && contexts.get(config) !== readToken()) {
      throw new axios.CanceledError('Session changed');
    }
  }

  client.interceptors.request.use(
    config => {
      const token = readToken();
      contexts.set(config, token);
      if (token && !config.headers.has('Authorization')) {
        config.headers.set('Authorization', 'Bearer ' + token);
      }
      return config;
    },
    error => { throw error; },
    { synchronous: true },
  );
  client.interceptors.response.use(
    response => {
      check(response.config);
      return response;
    },
    error => {
      check(error?.config);
      throw error;
    },
  );
}
