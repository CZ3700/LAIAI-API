import type { pgApi, PGAsset, PGMessage } from './pg2026Api';
import { safeMediaUrl, wasCanceled } from './mediaResults.ts';

type Image = { type: 'image'; url?: string; name?: string; asset_id?: number };

export function parts(message: Pick<PGMessage, 'parts'>): Image[] {
  try {
    const items = JSON.parse(message.parts || '[]');
    return Array.isArray(items) ? items.filter(p => p?.type === 'image') : [];
  } catch { return []; }
}

export class ImageUnavailable extends Error {}

// Refresh before creating or appending a message. Older clients only recorded
// a URL. Never fall back to that URL when a stable reference has gone away.
export async function prepareChat(
  history: PGMessage[], content: string, attachments: PGAsset[],
  resolve: typeof pgApi.resolveImages, signal: AbortSignal,
) {
  signal.throwIfAborted();
  const images = attachments.map(a => ({ type: 'image' as const, name: a.file_name, asset_id: a.id }));
  const messages = history.map(m => ({
    role: m.role, content: m.content, images: m.role === 'user' ? parts(m) : [],
  }));
  messages.push({ role: 'user', content, images });
  const key = (p: Image) => p.asset_id ? 'id:' + p.asset_id : 'url:' + p.url;
  const unique = new Map(messages.flatMap(m => m.images.map(p => [key(p), p] as const)));
  const refs = Array.from(unique.values());
  const urls = new Map<string, string>();
  for (let i = 0; i < refs.length; i += 100) {
    const batch = refs.slice(i, i + 100);
    try {
      const { data } = await resolve(batch.map(p => p.asset_id ? { asset_id: p.asset_id } : { url: p.url }), signal);
      signal.throwIfAborted();
      batch.forEach((p, j) => {
        const url = safeMediaUrl(data[j]);
        if (!url.startsWith('https://')) throw new ImageUnavailable();
        urls.set(key(p), url);
      });
    } catch (error) {
      if (wasCanceled(error)) throw error;
      throw new ImageUnavailable();
    }
  }
  const prompts = messages.map(m => ({
    role: m.role, content: !m.images.length ? m.content : [
      ...(m.content ? [{ type: 'text', text: m.content }] : []),
      ...m.images.map(p => ({ type: 'image_url', image_url: { url: urls.get(key(p)) } })),
    ],
  }));
  return { images, prompts };
}
