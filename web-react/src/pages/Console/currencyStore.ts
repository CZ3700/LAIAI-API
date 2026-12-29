import {
  currencyOffer, usdOnly, type Currency, type CurrencyAccount, type CurrencyConfig,
  type CurrencyOffer, type CurrencyPreference, type CurrencyScope,
} from './displayCurrency.ts';

interface CurrencyTransport {
  read(signal: AbortSignal): Promise<{ config: CurrencyConfig; me: CurrencyAccount }>;
  update(body: { display_currency: Currency }, signal: AbortSignal): Promise<CurrencyPreference>;
}

interface CurrencyState extends CurrencyOffer {
  scope: CurrencyScope | null;
  loading: boolean;
  saving: boolean;
  failed: boolean;
}

export const idleCurrency: CurrencyState = {
  ...usdOnly, scope: null, loading: false, saving: false, failed: false,
};

export function sameCurrencyScope(a: CurrencyScope | null, b: CurrencyScope | null) {
  return Boolean(a && b && a.userId === b.userId && a.orgId === b.orgId);
}

// One shared read per signed-in account/organization. The authentication
// subscription resets this store on session changes, even for the same user.
export function createCurrencyStore(transport: CurrencyTransport) {
  let state = idleCurrency;
  let pending: AbortController | null = null;
  const subscribers = new Set<() => void>();

  function publish(next: CurrencyState) {
    state = next;
    subscribers.forEach(notify => notify());
  }

  function reset() {
    pending?.abort();
    pending = null;
    publish(idleCurrency);
  }

  async function load(scope: CurrencyScope | null, force = false) {
    if (!scope) return;
    const same = sameCurrencyScope(scope, state.scope);
    if (same && (state.saving || state.loading || (!force && !state.failed))) return;
    pending?.abort();
    const controller = new AbortController();
    pending = controller;
    publish({ ...(same ? state : idleCurrency), scope, loading: true, failed: false });
    try {
      const { config, me } = await transport.read(controller.signal);
      if (controller.signal.aborted) return;
      publish({ ...idleCurrency, scope, ...currencyOffer(config, me, scope) });
    } catch {
      if (!controller.signal.aborted) publish({ ...idleCurrency, scope, failed: true });
    } finally {
      if (pending === controller) pending = null;
    }
  }

  async function save(scope: CurrencyScope | null, currency: Currency) {
    if (!sameCurrencyScope(scope, state.scope) || !state.available || state.loading || state.saving) return false;
    if (currency !== 'USD' && currency !== 'CNY') return false;
    if (state.currency === currency) return true;
    const controller = new AbortController();
    pending = controller;
    publish({ ...state, saving: true });
    try {
      const result = await transport.update({ display_currency: currency }, controller.signal);
      if (controller.signal.aborted) return false;
      if (result.currency_display_available === false) {
        publish({ ...idleCurrency, scope });
        return false;
      }
      if (result.currency_display_available !== true || result.display_currency !== currency) return false;
      publish({ ...state, currency, saving: false });
      return true;
    } catch {
      return false;
    } finally {
      if (pending === controller) {
        pending = null;
        if (state.saving) publish({ ...state, saving: false });
      }
    }
  }

  return {
    load, save, reset,
    snapshot: () => state,
    subscribe(notify: () => void) {
      subscribers.add(notify);
      return () => { subscribers.delete(notify); };
    },
  };
}
