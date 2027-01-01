type Id = string | number;
type Label = { id: Id | null; name: string; name_en?: string; logo?: string };
type Model = {
  provider_id?: Id; provider_name?: string; provider_name_en?: string; provider_logo?: string;
  type_id?: Id; type_name?: string; type_name_en?: string; variants?: { type_id?: Id }[];
};
type Category = { type: Label; total: number };
type Section<T> = {
  brand: Label | null;
  type: Label | null;
  total: number;
  categories: Category[];
  groups: { type: Label | null; total: number; items: T[] }[];
};

// Bucket the already-filtered routes. Admin order wins, and unknown entries
// stay visible at the end without creating a filter the API can't resolve.
function buckets<T>(rows: T[], order: Label[], identify: (row: T) => Label) {
  const byKey = new Map<string, { label: Label; items: T[] }>();
  for (const label of order) byKey.set(String(label.id), { label, items: [] });
  for (const row of rows) {
    const value = identify(row);
    const key = value.id == null ? 'name:' + value.name : String(value.id);
    let entry = byKey.get(key);
    if (!entry) {
      entry = { label: { ...value, id: null }, items: [] };
      byKey.set(key, entry);
    }
    entry.items.push(row);
  }
  const groups = Array.from(byKey.values()).filter(group => group.items.length);
  // A row without an ID or a name is the legacy final 'Other' group.
  return groups.sort((a, b) => Number(!a.label.name) - Number(!b.label.name));
}

export function catalogueSections<T extends Model>(
  models: T[], providers: Label[], types: Label[],
  sort: 'popular' | 'newest' | 'name', selectedType: Id | null, limit: number,
) {
  const byType = (items: T[]) => buckets(items, types, item => {
    const name = item.type_name || '';
    const id = item.type_id || item.variants?.find(v => v.type_id)?.type_id
      || (name && types.find(t => t.name.toLowerCase() === name.toLowerCase())?.id);
    return { id: id || null, name, name_en: item.type_name_en };
  });
  const recommended = sort === 'popular';
  const sections = recommended ? buckets(models, providers, m => ({
    id: m.provider_id || null, name: m.provider_name || '', name_en: m.provider_name_en, logo: m.provider_logo,
  })) : byType(models);
  const result: Section<T>[] = [];
  let remaining = limit;
  // Slice only after grouping. An early slice moves cards between batches and
  // makes the counts or category shortcuts depend on the scroll position.
  for (const { label, items } of sections) {
    if (remaining <= 0) break;
    const nested = recommended && selectedType == null ? byType(items) : [];
    const groups: Section<T>['groups'] = [];
    for (const child of nested.length ? nested : [{ label: null, items }]) {
      if (remaining <= 0) break;
      const shown = child.items.slice(0, remaining);
      groups.push({ type: child.label, total: child.items.length, items: shown });
      remaining -= shown.length;
    }
    result.push({
      brand: recommended ? label : null, type: recommended ? null : label, total: items.length,
      categories: nested.map(child => ({ type: child.label, total: child.items.length })),
      groups,
    });
  }
  return result;
}
