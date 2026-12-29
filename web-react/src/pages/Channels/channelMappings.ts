type CatalogModel = { mid?: string | number; model_id?: string };

export function selectionModelId(models: CatalogModel[], midOrId: string): string {
  const key = String(midOrId);
  return models.find(model => String(model.mid) === key)?.model_id?.trim() || key;
}

// The relay, not the browser, interprets prefixes and ordered or legacy regexes.
function isPattern(key: string) {
  return key.endsWith('*') || key.startsWith('re:') || key.startsWith('re[');
}

// Exact aliases follow a stable mid while the request id is being edited. An
// unlisted id or rule outside this selection must survive unrelated edits.
export function rekeyMappingToSelection<T>(
  stored: Record<string, T> | null | undefined,
  selected: string[],
  models: CatalogModel[],
  action: 'hydrate' | 'change' = 'hydrate',
): Record<string, T> {
  const remaining = new Map(Object.entries(stored ?? {}));
  const draft = new Map<string, T>();
  const ids = new Map(models.map(m => [String(m.mid), m.model_id?.trim()]));
  for (const mid of selected) {
    const id = ids.get(mid);
    const key = id && remaining.has(id) && !isPattern(id) ? id : mid;
    if (remaining.has(key)) {
      draft.set(mid, remaining.get(key)!);
      remaining.delete(key);
    }
  }

  // Legacy records could have only the old request id after a catalog rename.
  if (action === 'hydrate' && selected.length === 1 && ids.get(selected[0]) && !draft.size && remaining.size === 1) {
    const [oldId, value] = [...remaining][0];
    if (!isPattern(oldId) && !ids.has(oldId) && !models.some(m => m.model_id === oldId)) {
      draft.set(selected[0], value);
      remaining.delete(oldId);
    }
  }
  return Object.fromEntries([...remaining, ...draft]);
}

export function rekeyMappingToModelId<T>(
  bySelection: Record<string, T>,
  models: CatalogModel[],
  selected: string[],
): Record<string, T> {
  const bound = new Set(selected.map(String));
  const ids = new Map(models.map(m => [String(m.mid), m.model_id?.trim()]));
  const result = new Map<string, T>();
  for (const [key, value] of Object.entries(bySelection)) {
    const id = bound.has(key) ? ids.get(key) : undefined;
    if (id || !result.has(key)) result.set(id || key, value);
  }
  return Object.fromEntries(result);
}
