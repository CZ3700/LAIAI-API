import type { PGAsset, PGMediaType, PGSkill } from '../services/pg2026Api';

export interface LibraryPage<T> {
  data: T[];
  page: number;
  per_page: number;
  total: number;
}

export function mergePage<T extends { id: number }>(previous: T[], page: LibraryPage<T>) {
  if (!Array.isArray(page?.data) || !Number.isInteger(page.page) || page.page < 1
    || !Number.isInteger(page.per_page) || page.per_page < 1 || !Number.isInteger(page.total)) {
    throw new Error('Invalid page');
  }
  const rows = new Map((page.page === 1 ? [] : previous).map(row => [row.id, row]));
  for (const value of page.data) rows.set(value.id, value);
  return { items: [...rows.values()], hasMore: page.page * page.per_page < page.total, total: page.total };
}

export function addSelection(previous: Map<number, PGAsset>, assets: PGAsset[], multiple: boolean, max: number) {
  const next = multiple ? new Map(previous) : new Map<number, PGAsset>();
  const limit = multiple ? max : Math.min(max, 1);
  for (const asset of assets) {
    if (next.size >= limit) break;
    next.set(asset.id, asset);
  }
  return next;
}

export function skillValues(raw: string): string[] {
  try {
    const values: unknown = JSON.parse(raw);
    if (Array.isArray(values)) return [...new Set(values.filter((v): v is string => typeof v === 'string' && !!v.trim()))];
  } catch { /* Legacy skills may have unset optional fields. */ }
  return [];
}

export function triggerWords(raw = '') {
  return [...new Set(raw.split(/[,，、]/).map(value => value.trim()).filter(Boolean))];
}

export function usableSkill(skill: PGSkill): boolean {
  return skill.enabled === 1 && skillValues(skill.applies_to).includes('chat');
}

export function uploadType(file: File, filter: PGMediaType | 'all'): PGMediaType | undefined {
  const media = file.type.split('/')[0]?.toLowerCase();
  if (!file.size || (filter !== 'all' && filter !== media)) return;
  if (media === 'image' || media === 'audio' || media === 'video') return media;
}
