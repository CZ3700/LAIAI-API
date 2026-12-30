import { useCallback, useEffect, useRef, useState } from 'react';

export type ResourceState = 'loading' | 'ready' | 'error';

// Keep the last successful value on refresh failure. New queries supersede
// older requests and never let their responses replace newer selections.
export function useResource<T>(load: (signal: AbortSignal) => Promise<T>, initial: T) {
  const [data, setData] = useState(initial);
  const [state, setState] = useState<ResourceState>('loading');
  const active = useRef<AbortController | null>(null);
  const mounted = useRef(false);
  const refresh = useCallback(async () => {
    if (!mounted.current) return;
    active.current?.abort();
    const controller = new AbortController();
    active.current = controller;
    setState('loading');
    try {
      const next = await load(controller.signal);
      if (controller.signal.aborted) return;
      setData(next);
      setState('ready');
    } catch {
      if (!controller.signal.aborted) setState('error');
    }
  }, [load]);
  useEffect(() => {
    mounted.current = true;
    void refresh();
    return () => {
      mounted.current = false;
      active.current?.abort();
    };
  }, [refresh]);
  return { data, setData, state, refresh };
}
