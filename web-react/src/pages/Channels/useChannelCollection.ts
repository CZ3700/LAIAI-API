import { useCallback, useEffect, useRef, useState } from 'react';
import { QueryGuard } from '../../utils/queryGuard';
import request from '../../utils/request';

// Empty catalogs are valid. Only a completed request can tell the editor
// whether an id is missing, and an older request must not overwrite a retry.
export function useChannelCollection<T>(path: string) {
  const guard = useRef(new QueryGuard());
  const [rows, setRows] = useState<T[]>([]);
  const [phase, setPhase] = useState<'loading' | 'ready' | 'failed'>('loading');
  const refresh = useCallback(async () => {
    const signal = guard.current.begin();
    setPhase('loading');
    try {
      const result = await request.get<unknown, { data: T[] | null }>(path, { signal, handleErrorInline: true });
      if (signal.aborted) return;
      if (result?.data !== null && !Array.isArray(result?.data)) throw new Error('Invalid collection');
      setRows(result.data ?? []);
      setPhase('ready');
    } catch {
      if (!signal.aborted) setPhase('failed');
    }
  }, [path]);

  useEffect(() => {
    const current = guard.current;
    void refresh();
    return () => current.dispose();
  }, [refresh]);
  return { rows, setRows, phase, refresh };
}
