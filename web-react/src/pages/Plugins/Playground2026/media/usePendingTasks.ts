import { useCallback, useEffect, useRef, useState } from 'react';
import i18n from 'i18next';
import { pgApi, type PGAsset } from '../services/pg2026Api';
import { recoverPending, saveVideoReceipt, settleTask, type PendingVideo } from '../services/taskSettlement';
import { wasCanceled } from '../services/mediaResults';
import type { ResourceState } from './useResource';

export function usePendingTasks(storageConfigured: boolean | undefined, bump: () => void, refreshStats: () => Promise<void>) {
  // Work ids exist before submission, including when a provider immediately
  // returns a playable URL without assigning a task id.
  const queue = useRef(new Map<number, PendingVideo>());
  const [state, setState] = useState<ResourceState>('loading');
  const [attempt, setAttempt] = useState(0);
  const [recovered, setRecovered] = useState(false);
  const [tracking, setTracking] = useState(false);
  const [linkingVideo, setLinkingVideo] = useState(false);
  const syncQueue = useCallback(() => {
    setTracking(queue.current.size > 0);
    setLinkingVideo(Array.from(queue.current.values()).some(entry => entry.pendingLink));
  }, []);
  const register = useCallback((asset: PendingVideo) => {
    if (asset.status === 'pending' && (asset.upstream_task_id || asset.pendingLink)) {
      queue.current.set(asset.id, asset);
      setTracking(true);
      if (asset.pendingLink) setLinkingVideo(true);
    }
    bump();
  }, [bump]);
  const forget = useCallback((asset: PGAsset) => {
    queue.current.delete(asset.id);
    syncQueue();
  }, [syncQueue]);

  useEffect(() => {
    const controller = new AbortController();
    const { signal } = controller;
    setState('loading');
    void recoverPending(pgApi.listAssets, asset => {
      if (!queue.current.has(asset.id)) queue.current.set(asset.id, asset);
    }, signal).then(() => {
      if (!signal.aborted) setState('ready');
    }).catch(() => {
      if (!signal.aborted) setState('error');
    }).finally(() => {
      if (signal.aborted) return;
      setRecovered(true);
      syncQueue();
    });
    return () => controller.abort();
  }, [attempt, syncQueue]);

  useEffect(() => {
    if (!recovered || !tracking || storageConfigured === undefined) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer: number;
    let retry = 0;
    const poll = async () => {
      if (signal.aborted) return;
      const pending = Array.from(queue.current.values());
      let changed = false;
      let failed = false;
      const worker = async () => {
        while (pending.length && !signal.aborted) {
          const entry = pending.shift()!;
          const id = entry.id;
          if (queue.current.get(id) !== entry) continue;
          try {
            const asset = await saveVideoReceipt(pgApi, entry, storageConfigured, signal);
            if (signal.aborted || !queue.current.has(id)) continue;
            if (entry.pendingLink) {
              changed = true;
              if (asset.status !== 'pending') {
                queue.current.delete(id);
                continue;
              }
              queue.current.set(id, asset);
            }
            const task = await pgApi.getTaskStatus(asset.upstream_task_id, signal);
            if (signal.aborted || !queue.current.has(id)) continue;
            if (await settleTask(pgApi, asset, task, storageConfigured, i18n.t('studio:media.noResult'), signal)) {
              queue.current.delete(id);
              changed = true;
            }
          } catch (error: any) {
            if (signal.aborted || wasCanceled(error)) return;
            if (!queue.current.has(id)) continue;
            if (error?.response?.status === 404) {
              // Missing task, or the pending record was deleted elsewhere.
              try {
                await pgApi.patchAssetRecord(id, { status: 'error', error_message: i18n.t('studio:media.taskMissing') }, signal);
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
      syncQueue();
      if (queue.current.size) timer = window.setTimeout(poll, 4000 * 2 ** retry);
    };
    void poll();
    return () => {
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [attempt, bump, recovered, refreshStats, storageConfigured, syncQueue, tracking]);

  return {
    pendingState: state,
    linkingVideo,
    registerPendingTask: register,
    forgetPendingTask: forget,
    refreshPendingTasks: useCallback(() => setAttempt(n => n + 1), []),
  };
}
