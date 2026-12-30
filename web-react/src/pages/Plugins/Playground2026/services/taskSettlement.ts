import type { pgApi, PGAsset } from './pg2026Api';
import { isRelayContentUrl, mediaError, readMediaTask, wasCanceled } from './mediaResults.ts';

type TaskApi = Pick<typeof pgApi, 'persistAsset' | 'patchAssetRecord'>;

export async function recoverPending(
  list: typeof pgApi.listAssets, register: (asset: PGAsset) => void, signal: AbortSignal,
) {
  for (let page = 1; ; page++) {
    const result = await list({ source: 'work', status: 'pending', per_page: 100, page }, signal);
    signal.throwIfAborted();
    if (!Array.isArray(result?.data)) throw new Error();
    for (const asset of result.data) {
      if (asset.status === 'pending' && asset.upstream_task_id) register(asset);
    }
    if (!result.data.length || page * (result.per_page || 100) >= result.total) break;
  }
}

async function persistOutput(api: TaskApi, asset: PGAsset, url: string, signal?: AbortSignal) {
  if (!/^https?:\/\//i.test(url) && !isRelayContentUrl(url)) return null;
  try {
    const stored = await api.persistAsset({ asset_id: asset.id, source_url: url, media_type: asset.media_type }, signal);
    if (!stored?.persisted) return null;
    return {
      ...asset, file_url: stored.file_url || url,
      file_size: stored.file_size || asset.file_size, object_key: stored.object_key || asset.object_key,
    };
  } catch (error) {
    if (wasCanceled(error)) throw error;
    return null;
  }
}

// Returning false leaves a queued/running task in the poller. A write failure
// rejects so the caller keeps the same task instead of resubmitting it.
export async function settleTask(
  api: TaskApi, asset: PGAsset, raw: unknown, storageConfigured: boolean, fallback: string, signal?: AbortSignal,
) {
  const result = readMediaTask(raw, asset.upstream_task_id);
  if (result.status === 'pending') return false;
  if (result.status === 'error') {
    await api.patchAssetRecord(asset.id, { status: 'error', error_message: result.error || fallback }, signal);
    return true;
  }
  if (storageConfigured && await persistOutput(api, asset, result.url, signal)) return true;
  signal?.throwIfAborted();
  await api.patchAssetRecord(asset.id, { status: 'done', file_url: result.url }, signal);
  return true;
}

type SubmissionApi = TaskApi & Pick<typeof pgApi, 'createAssetRecord'>;

export async function submitVideoTask(
  api: SubmissionApi,
  request: () => Promise<unknown>,
  metadata: Parameters<SubmissionApi['createAssetRecord']>[0],
  signal: AbortSignal,
  register: (asset: PGAsset) => void,
  fallback: string,
  storageConfigured = false,
) {
  // A failed write must never trigger a second billable submission. Register
  // a task locally even when the first attempt to link the record failed.
  signal.throwIfAborted();
  const asset = await api.createAssetRecord({
    ...metadata, media_type: 'video', source_type: 'work', status: 'pending',
  }, signal);
  signal.throwIfAborted();
  let task;
  try {
    task = readMediaTask(await request());
    signal.throwIfAborted();
    if (task.status === 'error' || (!task.id && !task.url)) throw new Error(task.error || fallback);
  } catch (error) {
    if (!wasCanceled(error) && !signal.aborted) {
      await api.patchAssetRecord(asset.id, {
        status: 'error', error_message: mediaError(error, fallback),
      }, signal).catch(() => undefined);
    }
    throw error;
  }
  const patch = {
    ...(task.id ? { upstream_task_id: task.id } : {}),
    ...(task.status === 'done' ? { status: 'done', file_url: task.url } : {}),
  };
  let linked: PGAsset;
  try {
    linked = await api.patchAssetRecord(asset.id, patch, signal);
  } catch (error) {
    if (wasCanceled(error) || signal.aborted) throw error;
    const pending = { ...asset, upstream_task_id: task.id };
    register(pending);
    return { asset: pending, linked: false };
  }
  if (task.status === 'done' && storageConfigured) {
    linked = await persistOutput(api, linked, task.url, signal) ?? linked;
  }
  register(linked);
  return { asset: linked, linked: true };
}
