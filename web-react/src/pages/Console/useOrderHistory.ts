import { useEffect, useState } from 'react';
import request from '../../utils/request';
import { formatApiDateTime } from '../../utils/timedisplay';
import { readOrderPage, walletTime, type OrderQuery, type OrderResponse } from './walletRecords';

export function useOrderHistory({ page, provider, status, start_date, end_date, focus_order }: OrderQuery) {
  const [history, setHistory] = useState<ReturnType<typeof readOrderPage>>();
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState(false);
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    const params = { page, page_size: 10, provider, status, start_date, end_date, focus_order };
    setLoading(true);
    setError(false);
    request.get<unknown, OrderResponse>('/user/recharge_records', { params, signal, handleErrorInline: true })
      .then(response => {
        if (!signal.aborted) {
          setHistory(readOrderPage(response, params, time => formatApiDateTime(walletTime(time), 'YYYY-MM-DD')));
        }
      })
      .catch(() => { if (!signal.aborted) setError(true); })
      .finally(() => { if (!signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [page, provider, status, start_date, end_date, focus_order, revision]);

  return { history, error, loading, refresh: () => setRevision(value => value + 1) };
}
