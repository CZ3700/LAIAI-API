import { useCallback, useEffect, useMemo, useSyncExternalStore } from 'react';
import useAuthStore from '../../store/auth';
import { SKIP_ERR } from '../../utils/apiErr';
import { coreApi } from '../../utils/request';
import { createCurrencyStore, idleCurrency, sameCurrencyScope } from './currencyStore';
import {
  currencyFormatter, currencyScope, type Currency, type CurrencyAccount, type CurrencyConfig, type CurrencyPreference,
} from './displayCurrency';

const store = createCurrencyStore({
  async read(signal) {
    const options = { ...SKIP_ERR, signal, timeout: 10000 };
    const [config, me] = await Promise.all([
      coreApi.get<unknown, CurrencyConfig>('/config', options),
      coreApi.get<unknown, CurrencyAccount>('/me', options),
    ]);
    return { config, me };
  },
  update: (body, signal) => coreApi.put<unknown, CurrencyPreference>(
    '/me/preferences', body, { ...SKIP_ERR, signal, timeout: 10000 },
  ),
});

const unsubscribe = useAuthStore.subscribe((next, prev) => {
  if (prev.token !== next.token || prev.user?.id !== next.user?.id || prev.user?.org_id !== next.user?.org_id) {
    store.reset();
  }
});

if (import.meta.hot) import.meta.hot.dispose(() => { unsubscribe(); store.reset(); });

const noSubscription = () => () => {};
const idle = () => idleCurrency;

export function useDisplayCurrency(enabled = true) {
  const token = useAuthStore(state => enabled ? state.token : null);
  const id = useAuthStore(state => enabled ? state.user?.id : undefined);
  const org = useAuthStore(state => enabled ? state.user?.org_id : undefined);
  const scope = useMemo(() => currencyScope(enabled, Boolean(token), id, org), [enabled, token, id, org]);
  const shared = useSyncExternalStore(scope ? store.subscribe : noSubscription, scope ? store.snapshot : idle, idle);
  const state = sameCurrencyScope(scope, shared.scope) ? shared : idleCurrency;
  useEffect(() => { if (scope) void store.load(scope); }, [scope]);

  const reload = useCallback(() => store.load(scope, true), [scope]);
  const save = useCallback((currency: Currency) => store.save(scope, currency), [scope]);
  return useMemo(() => ({
    currency: state.currency, cnyPerUsd: state.cnyPerUsd, available: state.available,
    loading: state.loading, saving: state.saving, failed: state.failed, reload, save,
    ...currencyFormatter(state.currency, state.cnyPerUsd),
  }), [state, reload, save]);
}

export type DisplayCurrency = ReturnType<typeof useDisplayCurrency>;
export type { Currency, MoneyValue } from './displayCurrency';
