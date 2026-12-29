import type { ClassificationCount } from '../../types';

type Field = 'provider_id' | 'api_provider_id' | 'type_id';
type Classified = Partial<Record<Field, number>>;

// Count against the other filters, but keep the full set of choices for this source.
export function filterOptions(
  field: Field, items: Omit<ClassificationCount, 'count'>[],
  scope: Classified[], matching: Classified[], selected: number | null,
): ClassificationCount[] {
  const ids = new Set(scope.map(model => model[field] ?? 0));
  if (selected == null && ids.size < 2) return [];
  if (selected != null) ids.add(selected);
  const counts = new Map<number, number>();
  for (const model of matching) {
    const id = model[field] ?? 0;
    counts.set(id, (counts.get(id) ?? 0) + 1);
  }
  const options: ClassificationCount[] = [];
  for (const item of items) {
    const id = item.id ?? 0;
    if (ids.delete(id)) options.push({ ...item, id, count: counts.get(id) ?? 0 });
  }
  for (const id of ids) {
    options.push({ id, name: id ? '#' + id : '未分类', count: counts.get(id) ?? 0 });
  }
  return options;
}

export function addMatches(
  selected: string[], selectedIds: string[],
  matches: { mid: string; model_id: string }[], allowDuplicateModelId: boolean,
): string[] {
  const mids = new Set(selected);
  const ids = new Set(selectedIds);
  for (const model of matches) {
    if (!allowDuplicateModelId && ids.has(model.model_id)) continue;
    mids.add(model.mid);
    ids.add(model.model_id);
  }
  return [...mids];
}
