import { uiLanguages } from '../../../utils/language.ts';

type Translation = { title: string; content?: string };
type DocumentSource = {
  id: number;
  is_dir: number;
  title: string;
  content: string;
  translations?: Record<string, Translation>;
};
type Updates = Record<string, Partial<Translation>>;

export const translationLanguages = uiLanguages.filter(lang => lang !== 'zh');

export async function translateDocument(
  source: DocumentSource,
  translate: (text: string, lang: string) => Promise<string>,
  signal?: AbortSignal,
  progress?: (done: number) => void,
): Promise<Updates> {
  const updates: Updates = {};
  const fields = source.is_dir ? ['title'] as const : ['title', 'content'] as const;
  // Run sequentially to stop issuing billable requests on failure or cancellation.
  for (const lang of translationLanguages) {
    const translated: Partial<Translation> = {};
    for (const field of fields) {
      const text = source[field];
      if (!text?.trim()) continue;
      signal?.throwIfAborted();
      const value = await translate(text, lang);
      signal?.throwIfAborted();
      if (typeof value !== 'string' || !value.trim()) throw new Error('Empty translation');
      translated[field] = value;
    }
    updates[lang] = translated;
    progress?.(Object.keys(updates).length);
  }
  return updates;
}

export function mergeDocumentTranslations<T extends DocumentSource>(
  source: T, current: T | null, updates: Updates,
): T | null {
  if (!current || current.id !== source.id || current.title !== source.title ||
    current.content !== source.content || current.is_dir !== source.is_dir) return current;
  const translations = { ...current.translations };
  for (const [lang, fields] of Object.entries(updates)) {
    const initial = source.translations?.[lang];
    const latest = current.translations?.[lang];
    const merged = { title: '', ...latest };
    for (const key of ['title', 'content'] as const) {
      if (fields[key] && (initial?.[key] ?? '') === (latest?.[key] ?? '')) merged[key] = fields[key];
    }
    translations[lang] = merged;
  }
  return { ...current, translations };
}
