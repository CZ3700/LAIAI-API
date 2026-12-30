import i18n from 'i18next';
import type { pgApi, PGErrorMapping, PGAssetStatus, PGAsset } from './pg2026Api';

export const isRelayContentUrl = (url: string) =>
  /^\/v1\/(?:tasks\/[A-Za-z0-9_-]+\/artifacts\/[1-9]\d*|(?:videos|video\/generations)\/[A-Za-z0-9_-]+)\/content$/.test(url);

export function safeMediaUrl(value: unknown): string {
  if (typeof value !== 'string' || !value) return '';
  if (isRelayContentUrl(value)) return value;
  if (/^data:(?:image\/(?:jpeg|jpg|png|webp|gif)|audio\/[a-z0-9.+-]+|video\/[a-z0-9.+-]+);base64,/i.test(value)) return value;
  if (!/^(?:blob:)?https?:\/\/[^/\s]+/i.test(value)) return '';
  try {
    const parsed = new URL(value.replace(/^blob:/i, ''));
    return parsed.hostname && !parsed.username && !parsed.password ? value : '';
  } catch {
    return '';
  }
}

export function mediaRatio(value: string) {
  if (value === 'adaptive') return i18n.t('studio:params.aspect_adaptive');
  if (value === 'smart' || value === 'auto') return i18n.t('studio:params.opt_auto');
  return value;
}

export function mediaErrorKey(message: string) {
  const text = message.trim().toLowerCase();
  if (/insufficient[ _-](quota|balance|credit|funds)|quota[ _-](exceeded|exhausted)|balance[ _-](not enough|too low)|余额不足|额度不足/.test(text)) return 'insufficientQuota';
  if (/billing[ _-](error|failed)|pricing (not found|unavailable)|price not configured/.test(text)) return 'billingError';
  if (/too many requests|rate[ _-]limit|请求过于频繁/.test(text)) return 'rateLimit';
  if (/model (is )?(not found|unavailable|not available|disabled|not allowed)|no available channel/.test(text)) return 'modelUnavailable';
  if (/^network error|timed? ?out|timeout of \d+ms exceeded|failed to fetch/.test(text)) return 'networkError';
  if (/audio synthesis failed at upstream|upstream audio incomplete/.test(text)) return 'audioFailed';
  if (/^forbidden$|^access denied|permission denied/.test(text)) return 'permissionDenied';
  if (/task cannot be cancel/.test(text)) return 'cannotCancel';
  if (/^cancel(l)?ed$/.test(text)) return 'cancelled';
  return '';
}

export function mediaError(error: unknown, fallback: string, mappings: PGErrorMapping[] = []) {
  const e = error as Record<string, any> | null;
  const data = e?.response?.data ?? e;
  const msg = [data?.error?.message, data?.error, data?.fail_reason, data?.message, data?.detail, data]
    .find(s => typeof s === 'string' && s.trim() && !s.trimStart().startsWith('<'))?.trim();
  if (!msg) return fallback;
  const lower = msg.toLowerCase();
  const mapped = mappings.find(m => m.pattern && lower.includes(m.pattern.toLowerCase()))?.message;
  if (mapped) return mapped;
  const key = mediaErrorKey(msg);
  if (key && i18n.isInitialized) return i18n.t('studio:media.' + key, { defaultValue: fallback || msg });
  return e?.name === 'AxiosError' && !e.response ? fallback : msg;
}

export const wasCanceled = (error: unknown) => {
  const e = error as Record<string, unknown> | null;
  return e?.name === 'AbortError' || e?.name === 'CanceledError' || e?.code === 'ERR_CANCELED';
};

// Browser CSP only permits HTTPS and same-origin video. Keep insecure
// upstream URLs on the server and request content with the user's session.
function videoSource(location: string, id: string) {
  return /^http:\/\//i.test(location) && id && /^[A-Za-z0-9_-]+$/.test(id)
    ? '/v1/videos/' + id + '/content' : location;
}

export function playableAsset(asset: PGAsset): PGAsset {
  if (asset.media_type !== 'video' || asset.source_type !== 'work' || asset.object_key) return asset;
  return { ...asset, file_url: videoSource(asset.file_url, asset.upstream_task_id) };
}

export interface TaskArtifact {
  ordinal: number;
  kind: 'video' | 'image' | 'audio' | 'cover' | 'last_frame';
  url: string;
  byte_size?: number;
  duration_ms?: number;
  resolution?: string;
}

export function taskArtifacts(response: unknown, taskId: string): TaskArtifact[] {
  const envelope = response as { id?: string; artifacts?: TaskArtifact[] } | null;
  if (!taskId || envelope?.id !== taskId || !Array.isArray(envelope.artifacts)) return [];
  const seen = new Set<number>();
  return envelope.artifacts.filter(item => {
    if (!item || !['video', 'image', 'audio', 'cover', 'last_frame'].includes(item.kind)) return false;
    if (!Number.isSafeInteger(item.ordinal) || seen.has(item.ordinal)) return false;
    if (item.url !== '/v1/tasks/' + taskId + '/artifacts/' + item.ordinal + '/content' || !isRelayContentUrl(item.url)) return false;
    seen.add(item.ordinal);
    return true;
  }).sort((a, b) => a.ordinal - b.ordinal);
}

// A stored file no longer identifies its workflow version. Both versions
// have a status endpoint, and V2 includes the same artifact list there.
export async function loadTaskOutputs(
  api: Pick<typeof pgApi, 'getTaskStatus' | 'listTaskArtifacts'>,
  id: string, url: string, signal?: AbortSignal,
) {
  if (isRelayContentUrl(url) && url.startsWith('/v1/tasks/' + id + '/artifacts/')) {
    return api.listTaskArtifacts(id, signal);
  }
  return taskArtifacts(await api.getTaskStatus(id, signal), id);
}

export function readMediaTask(response: unknown, knownId = ''): { id: string; status: PGAssetStatus; url: string; error: string } {
  const r = (response || {}) as Record<string, any>;
  const id = String(r.task_id || r.id || r.data?.task_id || knownId || '').trim();
  const state = String(r.status || r.data?.status || '').toLowerCase();
  const location = [r.result_url, r.video_url, r.result?.video_url, r.output?.video_url, r.output?.url, r.data?.url, r.data?.video_url, r.data?.[0]?.url, r.url]
    .map(safeMediaUrl).find(value => value && !value.startsWith('blob:')) || '';
  const url = videoSource(location, id) || taskArtifacts(r, id).find(a => a.kind === 'video')?.url || '';
  const failed = ['failed', 'error', 'canceled', 'cancelled', 'expired'].includes(state) || Boolean(r.error);
  const finished = ['succeeded', 'success', 'completed', 'done'].includes(state);
  let status: PGAssetStatus = 'pending';
  if (failed || (finished && !url)) status = 'error';
  else if (finished || (!state && url)) status = 'done';
  return { id, status, url, error: status === 'error' ? mediaError(r, '') : '' };
}

// CSP intentionally limits network connections. Decode inline bytes locally,
// in base64-aligned pieces so a large image does not need another full string.
export function inlineImageBlob(url: string): Blob {
  const header = /^data:(image\/(?:jpeg|jpg|png|webp|gif));base64,/i.exec(url);
  if (!header || header[0].length === url.length) throw new Error();
  const chunks: BlobPart[] = [];
  const block = 64 * 1024;
  for (let i = header[0].length; i < url.length; i += block) {
    const bytes = atob(url.slice(i, i + block));
    chunks.push(Uint8Array.from(bytes, c => c.charCodeAt(0)));
  }
  const blob = new Blob(chunks, { type: header[1].toLowerCase().replace('jpg', 'jpeg') });
  if (!blob.size) throw new Error();
  return blob;
}

export function readImageResults(response: unknown, format = 'png'): string[] {
  const r = (response || {}) as Record<string, any>;
  const entries = Array.isArray(r.data) ? r.data : [r.data || r.result || r];
  const mime = ['webp', 'jpeg', 'jpg', 'png'].includes(format) ? format.replace('jpg', 'jpeg') : 'png';
  return entries.map(entry => {
    const url = safeMediaUrl(entry?.url || entry?.image_url || entry);
    const b64 = typeof entry?.b64_json === 'string' ? entry.b64_json.trim() : '';
    const allowed = /^https?:|^data:image\/|^\/v1\//i.test(url);
    return (allowed && url) || (b64 ? 'data:image/' + mime + ';base64,' + b64 : '');
  }).filter(Boolean);
}

export type ChatDelta = { content?: string; reasoning?: string; usage?: unknown };

// The relay normally emits one JSON value per data line. Some compatible
// providers send a final JSON response even with stream=true.
export async function streamCompletion(
  stream: ReadableStream<Uint8Array>,
  onDelta: (delta: ChatDelta) => void,
) {
  const reader = stream.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  let done = false;
  let finished = false;
  let hasText = false;
  function processLine(raw: string) {
    const line = raw.trim();
    if (!line || line.startsWith(':') || /^(event|id|retry):/.test(line)) return;
    const data = line.startsWith('data:') ? line.slice(5).trim() : line;
    if (data === '[DONE]') {
      done = true;
      return;
    }
    if (!data) return;
    let parsed;
    try { parsed = JSON.parse(data); } catch { throw new Error(); }
    if (parsed?.error) throw new Error(mediaError(parsed, ''));
    const choice = parsed?.choices?.[0];
    const delta = choice?.delta || choice?.message;
    const reasoning = delta?.reasoning_content || delta?.reasoning || '';
    const content = typeof delta?.content === 'string' ? delta.content : '';
    if (choice?.finish_reason || choice?.message) finished = true;
    if (content || reasoning) hasText = true;
    if (content || reasoning || parsed?.usage) onDelta({ content, reasoning, usage: parsed.usage });
  }
  try {
    while (!done) {
      const chunk = await reader.read();
      buffer += decoder.decode(chunk.value, { stream: !chunk.done });
      const lines = buffer.split(/\r?\n/);
      buffer = lines.pop() || '';
      for (const line of lines) {
        processLine(line);
        if (done) break;
      }
      if (chunk.done) {
        if (!done) processLine(buffer);
        break;
      }
    }
    if (!hasText || !(done || finished)) throw new Error();
  } finally {
    await reader.cancel().catch(() => undefined);
    reader.releaseLock();
  }
}
