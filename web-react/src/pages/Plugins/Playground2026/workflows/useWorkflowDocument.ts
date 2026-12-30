import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { App } from 'antd';
import useAuthStore, { currentRequestToken } from '../../../../store/auth';
import { usePlayground2026 } from '../context/Playground2026Context';
import { pgApi, type PGAsset, type WFCanvasData, type WFNode, type WFViewport } from '../services/pg2026Api';
import { createDraftWriter, type DraftState } from './draftWriter';
import { canvasForSave, defaultCanvasData, legacyAssetIds, MAX_CANVAS_BYTES, parseCanvasData, resolveAssetNodes } from './workflowGraph';

type Draft = WFCanvasData & { title: string };
type Snapshot = Pick<Draft, 'nodes' | 'edges'>;

// BrowserRouter's back/forward events cannot be blocked. On route teardown
// finish the write and retain an unsent draft in memory for that account only.
const leaving = new Map<string, { draft: Draft; saved: Promise<boolean> }>();
const empty = { ...defaultCanvasData(), title: '' };

export function useWorkflowDocument(workflowId: number) {
  const { message } = App.useApp();
  const { t } = useTranslation('studio');
  const { getSessionSignal } = usePlayground2026();
  const account = useAuthStore(s => [s.user?.org_id, s.user?.id, workflowId].join(':'));
  const [draft, setDraft] = useState<Draft>(empty);
  const current = useRef(draft);
  const [assets, setAssets] = useState<PGAsset[]>([]);
  const [state, setState] = useState<DraftState>('saved');
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState('');
  const [retry, setRetry] = useState(0);
  const [needsFit, setNeedsFit] = useState(false);
  const [, setHistoryRevision] = useState(0);
  const history = useRef({ snapshots: [] as Snapshot[], index: -1 });
  const cover = useRef('');
  const active = useRef(false);
  const latest = useRef({ message, t });
  latest.current = { message, t };

  // Only the server baseline can opt in to migration. Opening a workflow,
  // previewing JSON, or importing ids never links files by itself.
  const legacy = useMemo(() => new Set<number>(), [account]);
  const syncId = useRef(0);
  const refreshAssets = useCallback(async (ensureIds: number[] = []) => {
    const id = ++syncId.current;
    const res = await pgApi.listWorkflowAssets(workflowId, getSessionSignal());
    if (!Array.isArray(res?.data)) throw new Error(latest.current.t('library.loadFailed'));
    if (ensureIds.some(required => !res.data.some(asset => asset.id === required))) {
      throw new Error(latest.current.t('library.notLinked'));
    }
    if (id === syncId.current && active.current) setAssets(res.data);
    return res.data;
  }, [workflowId, getSessionSignal]);

  const linkLegacy = useCallback(async (nodes: WFNode[]) => {
    if (!legacy.size) return;
    const ids = legacyAssetIds(nodes, []).filter(id => legacy.has(id));
    if (!ids.length) return;
    const token = currentRequestToken();
    await pgApi.attachWorkflowAssets(workflowId, ids, getSessionSignal());
    if (token !== currentRequestToken()) throw new Error('changedAccount');
    const updated = await refreshAssets();
    for (const id of ids) legacy.delete(id);
    if (active.current && ids.some(id => !updated.some(item => item.id === id))) {
      latest.current.message.warning(latest.current.t('library.notLinked'));
    }
    return updated;
  }, [legacy, workflowId, refreshAssets, getSessionSignal]);

  const writer = useMemo(() => {
    const token = currentRequestToken();
    return createDraftWriter<Draft>(async ({ title, nodes, edges, viewport }) => {
      if (!token || currentRequestToken() !== token) throw new Error('changedAccount');
      const canvas_data = canvasForSave({ nodes, edges, viewport });
      if (new TextEncoder().encode(JSON.stringify(canvas_data)).length > MAX_CANVAS_BYTES) throw new Error('canvasLimit');
      await linkLegacy(nodes);
      if (currentRequestToken() !== token) throw new Error('changedAccount');
      await pgApi.updateWorkflow(workflowId, {
        name: title.trim() || latest.current.t('library.untitled'), canvas_data,
      });
    }, (next, error) => {
      if (active.current) setState(next);
      if (next === 'error' && token === currentRequestToken()) {
        const limit = error instanceof Error && error.message === 'canvasLimit';
        latest.current.message.error(latest.current.t(limit ? 'library.canvasLimit' : 'library.saveFailed'));
      }
    });
  }, [account, workflowId, linkLegacy]);

  const timer = useRef<number | undefined>(undefined);
  const save = useCallback((manual = false) => {
    window.clearTimeout(timer.current);
    if (manual && legacy.size && !writer.isDirty()) writer.set(current.current);
    return writer.flush();
  }, [writer, legacy]);

  useEffect(() => {
    active.current = true;
    const controller = new AbortController();
    const load = async () => {
      setLoadError('');
      setLoaded(false);
      const previous = leaving.get(account);
      const restore = previous && !(await previous.saved) ? previous.draft : undefined;
      if (controller.signal.aborted) return;
      try {
        const { workflow, assets: linked } = await pgApi.getWorkflow(workflowId, controller.signal);
        if (controller.signal.aborted) return;
        if (workflow?.id !== workflowId || !Array.isArray(linked)) throw new Error();
        const parsed = parseCanvasData(workflow.canvas_data);
        for (const id of legacyAssetIds(parsed.nodes, linked)) legacy.add(id);
        const baseline = restore || { ...parsed, title: workflow.name };
        current.current = baseline;
        setDraft(baseline);
        setAssets(linked);
        setNeedsFit(!restore && baseline.nodes.length > 0);
        cover.current = workflow.cover_url;
        history.current = { snapshots: [baseline], index: 0 };
        if (restore) {
          if (leaving.get(account) === previous) leaving.delete(account);
          writer.set(restore);
          setState('error');
          latest.current.message.warning(latest.current.t('library.restored'));
        }
        setLoaded(true);
      } catch (error) {
        if (controller.signal.aborted) return;
        const invalid = error instanceof SyntaxError || (error instanceof Error &&
          ['invalidCanvas', 'cycle', 'occupied', 'canvasLimit'].includes(error.message));
        setLoadError(invalid ? 'invalidCanvas' : 'loadFailed');
      }
    };
    const onUnload = (event: BeforeUnloadEvent) => {
      if (!writer.isDirty()) return;
      event.preventDefault();
      event.returnValue = true;
    };
    void load();
    window.addEventListener('beforeunload', onUnload);
    return () => {
      active.current = false;
      controller.abort();
      window.removeEventListener('beforeunload', onUnload);
      window.clearTimeout(timer.current);
      const pending = writer.pending();
      if (!pending) return;
      const value = { draft: pending, saved: save() };
      leaving.set(account, value);
      void value.saved.then(ok => {
        if (ok && leaving.get(account) === value) leaving.delete(account);
      });
    };
  }, [account, workflowId, writer, retry, save, legacy]);

  function remember({ nodes, edges }: Snapshot) {
    const h = history.current;
    const previous = h.snapshots[h.index];
    if (previous?.nodes === nodes && previous?.edges === edges) return;
    // All edits replace, never mutate, the affected node or edge.
    h.snapshots = h.snapshots.slice(0, h.index + 1).slice(-29);
    h.snapshots.push({ nodes, edges });
    h.index = h.snapshots.length - 1;
  }

  function edit(patch: Partial<Draft>, checkpoint = true) {
    if (!loaded || !active.current) return;
    const next = { ...current.current, ...patch };
    if (checkpoint) remember(next);
    current.current = next;
    setDraft(next);
    writer.set(next);
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(save, 950);
  }

  function moveHistory(delta: number) {
    const h = history.current;
    const snapshot = h.snapshots[h.index + delta];
    if (!snapshot) return;
    h.index += delta;
    edit({ nodes: snapshot.nodes, edges: snapshot.edges }, false);
  }

  async function prepareAssets() {
    return (await linkLegacy(current.current.nodes)) ?? refreshAssets();
  }

  async function attach(ids: number[]) {
    const added = ids.filter(id => !assets.some(asset => asset.id === id));
    if (added.length) await pgApi.attachWorkflowAssets(workflowId, added, getSessionSignal());
    const updated = await refreshAssets(ids);
    for (const id of ids) legacy.delete(id);
    return updated;
  }

  function addOutput(asset: PGAsset) {
    if (!active.current) return;
    syncId.current++;
    setAssets(rows => [asset, ...rows.filter(row => row.id !== asset.id)]);
    if (!cover.current && asset.media_type === 'image' && /^https?:\/\//i.test(asset.file_url)) {
      const url = new URL(asset.file_url);
      // Cover URLs are persisted, so don't write an expiring signature.
      if (url.search && !asset.object_key) return;
      cover.current = url.origin + url.pathname;
      void pgApi.updateWorkflow(workflowId, { cover_url: cover.current }).catch(() => {
        cover.current = '';
        latest.current.message.warning(latest.current.t('library.coverFailed'));
      });
    }
  }

  async function detach(assetId: number) {
    await pgApi.detachWorkflowAsset(workflowId, assetId);
    syncId.current++;
    setAssets(rows => rows.filter(row => row.id !== assetId));
    const nodes = current.current.nodes;
    const references = (node: WFNode) => node.type === 'asset' && node.data.asset_id === assetId;
    if (nodes.some(references)) edit({
      nodes: nodes.map(n => references(n)
        ? { ...n, data: { ...n.data, asset_id: null, url: '', name: '' } } : n),
    });
  }

  const nodes = useMemo(() => resolveAssetNodes(draft.nodes, assets), [draft.nodes, assets]);
  return {
    ...draft, nodes, assets, edit, current, state, save, loaded, loadError, retry: () => setRetry(v => v + 1),
    needsFit, fitted: (viewport: WFViewport) => {
      // Fitting the initial viewport is not a user edit.
      current.current = { ...current.current, viewport };
      setDraft(current.current);
      setNeedsFit(false);
    },
    moveHistory, checkpoint: () => {
      remember(current.current);
      setHistoryRevision(value => value + 1);
    },
    canUndo: history.current.index > 0,
    canRedo: history.current.index < history.current.snapshots.length - 1,
    attach, detach, addOutput, refreshAssets, prepareAssets,
  };
}
