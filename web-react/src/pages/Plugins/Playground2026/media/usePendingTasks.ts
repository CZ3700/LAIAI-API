import { useCallback, useEffect, useRef, useState } from 'react';
import i18n from 'i18next';
import { pgApi, type PGAsset } from '../services/pg2026Api';
import { recoverPending, settleTask } from '../services/taskSettlement';
import { wasCanceled } from '../services/mediaResults';
import type { ResourceState } from './useResource';

export function usePendingTasks(storageConfigured: boolean | undefined, bump: () => void, refreshStats: () => Promise<void>) {
  const queue = useRef(new Map<string, PGAsset>());
  const [state, setState] = useState<ResourceState>('loading');
  const [attempt, setAttempt] = useState(0);
  const [recovered, setRecovered] = useState(false);
  const [tracking, setTracking] = useState(false);
  const register = useCallback((asset: PGAsset) => {
    if (asset.status === 'pending' && asset.upstream_task_id) {
      queue.current.set(asset.upstream_task_id, asset);
      setTracking(true);
    }
    bump();
  }, [bump]);
  const forget = useCallback((asset: PGAsset) => {
    queue.current.delete(asset.upstream_task_id);
    if (!queue.current.size) setTracking(false);
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setState('loading');
    void recoverPending(pgApi.listAssets, asset => {
      queue.current.set(asset.upstream_task_id, asset);
    }, signal).then(() => {
      if (!signal.aborted) setState('ready');
    }).catch(() => {
      if (!signal.aborted) setState('error');
    }).finally(() => {
      if (signal.aborted) return;
      setRecovered(true);
      setTracking(queue.current.size > 0);
    });
    return () => controller.abort();
  }, [attempt]);

  useEffect(() => {
    if (!recovered || !tracking || storageConfigured === undefined) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number;
    let retry = 0;
    const poll = async () => {
      if (signal.aborted) return;
      const pending = Array.from(queue.current.entries());
      let changed = false;
      let failed = false;
      const worker = async () => {
        while (pending.length && !signal.aborted) {
          const [id, asset] = pending.shift()!;
          try {
            const task = await pgApi.getTaskStatus(id, signal);
            if (signal.aborted || !queue.current.has(id)) continue;
            if (await settleTask(pgApi, asset, task, storageConfigured, i18n.t('studio:media.noResult'), signal)) {
              queue.current.delete(id);
              changed = true;
            }
          } catch (error: any) {
            if (signal.aborted || wasCanceled(error)) return;
            if (error?.response?.status === 404) {
              // Missing task, or the pending record was deleted elsewhere.
              try {
                await pgApi.patchAssetRecord(asset.id, { status: 'error', error_message: i18n.t('studio:media.taskMissing') }, signal);
              } catch (write: any) {
                if (write?.response?.status !== 404) {
                  failed = true;
                  continue;
                }
              }
              queue.current.delete(id);
              changed = true;
            } else {
              failed = true;
            }
          }
        }
      };
      if (pending.length) {
        await Promise.all([worker(), worker(), worker()]);
        if (signal.aborted) return;
        retry = failed ? Math.min(retry + 1, 4) : 0;
        setState(failed ? 'error' : 'ready');
        if (changed) {
          bump();
          void refreshStats();
        }
      }
      if (queue.current.size) timer = window.setTimeout(poll, 4000 * 2 ** retry);
      else setTracking(false);
    };
    void poll();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [bump, recovered, refreshStats, storageConfigured, tracking]);

  return {
    pendingState: state,
    registerPendingTask: register,
    forgetPendingTask: forget,
    refreshPendingTasks: useCallback(() => setAttempt(n => n + 1), []),
  };
}
