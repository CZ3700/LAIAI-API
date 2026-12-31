import type { pgApi, PGAsset } from './pg2026Api';
import { isRelayContentUrl, mediaError, readMediaTask, wasCanceled } from './mediaResults.ts';

type TaskApi = Pick<typeof pgApi, 'persistAsset' | 'patchAssetRecord'>;

// Only the in-memory queue carries the complete patch. A successful write
// replaces the entry with the server record.
export type PendingVideo = PGAsset & {
  pendingLink?: { upstream_task_id?: string; status?: 'done'; file_url?: string };
};

export function videoReceipt(asset: PGAsset, task: ReturnType<typeof readMediaTask>): PendingVideo {
  return {
    ...asset, upstream_task_id: task.id,
    pendingLink: {
      ...(task.id ? { upstream_task_id: task.id } : {}),
      ...(task.status === 'done' ? { status: 'done', file_url: task.url } : {}),
    },
  };
}

// The tab can reload between the billable response and its acknowledgement.
// Keep only opaque task ids and only look them up for a server-returned work
// in the same organization and account. Never cache prompts or signed URLs.
function receiptKey(asset: PGAsset) {
  if (!asset.org_id || !asset.user_id || !asset.id ||
      asset.source_type !== 'work' || asset.media_type !== 'video') return;
  return `studio:receipt:${asset.org_id}:${asset.user_id}:${asset.id}`;
}

const taskId = /^[a-zA-Z0-9_-][a-zA-Z0-9._~-]{0,255}$/;

function cacheReceipt(asset: PGAsset, id?: string) {
  const key = receiptKey(asset);
  if (!key) return;
  try {
    if (!id) sessionStorage.removeItem(key);
    else if (taskId.test(id)) sessionStorage.setItem(key, id);
  } catch { /* The in-memory queue also works without tab storage. */ }
}

function restoreReceipt(asset: PGAsset): PendingVideo | undefined {
  if (asset.upstream_task_id) {
    cacheReceipt(asset);
    return asset;
  }
  const key = receiptKey(asset);
  if (!key) return;
  try {
    const id = sessionStorage.getItem(key);
    if (id && taskId.test(id)) return { ...asset, upstream_task_id: id, pendingLink: { upstream_task_id: id } };
  } catch { /* Tab storage may be disabled. */ }
}

export async function recoverPending(
  list: typeof pgApi.listAssets, register: (asset: PendingVideo) => void, signal: AbortSignal,
) {
  for (let page = 1; ; page++) {
    const result = await list({ source: 'work', status: 'pending', per_page: 100, page }, signal);
    signal.throwIfAborted();
    if (!Array.isArray(result?.data)) throw new Error();
    for (const asset of result.data) {
      if (asset.status !== 'pending') continue;
      const receipt = restoreReceipt(asset);
      if (receipt) register(receipt);
    }
    if (!result.data.length || page * (result.per_page || 100) >= result.total) break;
  }
}

export function temporaryWork(asset: PGAsset) {
  return asset.source_type === 'work' && asset.status === 'done' && !asset.object_key && !!asset.file_url;
}

export type ImageDownload = { id?: number; url: string };

// Retire a fallback only once the gallery has a usable replacement. A failed
// refresh or a different folder must not hide the provider's download URL.
export function pendingDownloads(links: ImageDownload[], visible: PGAsset[]) {
  if (!links.length || !visible.length) return links;
  const ready = new Set(visible.filter(a => a.status === 'done' && a.file_url).map(a => a.id));
  const remaining = links.filter(link => !link.id || !ready.has(link.id));
  return remaining.length === links.length ? links : remaining;
}

type CopyResult = { asset: PGAsset; reason?: never } | { asset?: never; reason: string };

// Copy the existing result only. A provider success and a durable copy are
// separate outcomes, including when a concurrent tab already saved the file.
export async function persistOutput(
  api: Pick<TaskApi, 'persistAsset'>, asset: PGAsset, url: string, signal?: AbortSignal,
): Promise<CopyResult> {
  signal?.throwIfAborted();
  if (asset.object_key) return { asset };
  if (!/^https?:\/\//i.test(url) && !isRelayContentUrl(url)) return { reason: 'failed' };
  try {
    const stored = await api.persistAsset({ asset_id: asset.id, source_url: url, media_type: asset.media_type }, signal);
    signal?.throwIfAborted();
    if (!stored?.persisted) return { reason: stored?.reason || 'failed' };
    return { asset: {
      ...asset, status: 'done', file_url: stored.file_url || url,
      file_size: stored.file_size ?? asset.file_size, object_key: stored.object_key || asset.object_key,
    } };
  } catch (error) {
    if (wasCanceled(error)) throw error;
    return { reason: 'failed' };
  }
}

// A timeout can happen before or after the database commits. Retry the
// idempotent metadata only, including the URL for synchronous responses.
export async function saveVideoReceipt(
  api: TaskApi, asset: PendingVideo, storageConfigured: boolean, signal?: AbortSignal,
): Promise<PGAsset> {
  signal?.throwIfAborted();
  const patch = asset.pendingLink;
  if (!patch) return asset;
  if (patch.upstream_task_id && !patch.file_url) cacheReceipt(asset, patch.upstream_task_id);
  const linked = await api.patchAssetRecord(asset.id, patch, signal);
  cacheReceipt(asset);
  if (!storageConfigured || !patch.file_url) return linked;
  return (await persistOutput(api, linked, patch.file_url, signal)).asset ?? linked;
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
  if (storageConfigured && (await persistOutput(api, asset, result.url, signal)).asset) return true;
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
  register: (asset: PendingVideo) => void,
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
  const pending = videoReceipt(asset, task);
  let linked: PGAsset;
  try {
    linked = await saveVideoReceipt(api, pending, storageConfigured, signal);
  } catch (error) {
    if (wasCanceled(error) || signal.aborted) throw error;
    register(pending);
    return { asset: pending, linked: false };
  }
  register(linked);
  return { asset: linked, linked: true };
}
