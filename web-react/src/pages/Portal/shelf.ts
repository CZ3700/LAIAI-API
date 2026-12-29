import { matchingIdentities, overviewModels } from './catalog.ts';
import { isTextModelType } from '../../utils/language.ts';
import type { PortalModelItem, PortalTypeItem } from './usePortalData';

// Indexes reference the eight decorative prints. Only the artwork uses this
// convention — capabilities, availability, prices and routes are catalog data.
export function plateFor(type: PortalTypeItem, index: number) {
  const label = [type.name_en, type.name].join(' ').toLowerCase();
  const start = /video|视频|影片/.test(label) ? 2
    : /image|picture|图像|圖像|图片|圖片/.test(label) ? 1
    : /speech|voice|audio|语音|語音|音频|音訊/.test(label) ? 4
    : /embed|vector|向量/.test(label) ? 3
    : [type.name, type.name_en].some(isTextModelType) ? 0
    : Math.abs(type.id) % 8;
  return (start + index * 5) % 8;
}

export function shelvesFor(models: PortalModelItem[], types: PortalTypeItem[]) {
  const plates = new Map<string, number>();
  const grouped = new Map<string, PortalModelItem[]>();
  for (const item of models) {
    const key = String(item.type_id);
    const group = grouped.get(key);
    if (group) group.push(item);
    else grouped.set(key, [item]);
  }

  const categories = types.flatMap(type => {
    const bucket = grouped.get(String(type.id));
    if (!bucket) return [];
    const items = overviewModels(bucket, null, bucket.length);
    items.forEach((model, i) => plates.set(model.model_id, plateFor(type, i)));
    return [{ type, items }];
  });

  // Show one of each available type first, then diversify providers. Use the
  // same model objects to preserve variants and entries without classification.
  const representatives = Array.from(grouped.values(), group => group[0]);
  const all = Array.from(new Set([...representatives, ...overviewModels(models, null, models.length)]));
  all.forEach((item, i) => {
    if (!plates.has(item.model_id)) plates.set(item.model_id, i % 8);
  });
  return { categories, plates, all };
}

export type Shelf = ReturnType<typeof shelvesFor>;

// Keep the original artwork and the active tab, even when the only matches
// are in another category. The counts tell the reader where to switch.
export function filterShelf(shelf: Shelf, query: string): Shelf {
  if (!query.trim()) return shelf;
  return {
    plates: shelf.plates,
    all: matchingIdentities(shelf.all, query),
    categories: shelf.categories.map(({ type, items }) => ({
      type, items: matchingIdentities(items, query),
    })),
  };
}

export function selectedShelf(shelf: Shelf, typeId: number | null, id: string) {
  const current = shelf.categories.find(group => group.type.id === typeId);
  const items = current?.items ?? shelf.all;
  const model = items.find(item => item.model_id === id) ?? items[0];
  return { items, model, type: current?.type ?? null };
}

export function directoryFor(type?: PortalTypeItem | null, query = '') {
  const params = new URLSearchParams({ tab: 'models' });
  if (type) params.set('type', String(type.id));
  if (query.trim()) params.set('q', query.trim());
  return '/home/models?' + params;
}
