import { providerMatches } from './providerBrand.ts';
import { isTextModelType } from '../../utils/language.ts';
import type { PortalModelItem, PortalTypeItem } from './usePortalData';

export function variantsOf(models: PortalModelItem[]) {
  return models.flatMap(model => model.variants?.length ? model.variants : [model])
    .filter(model => Boolean(model.model_id));
}

// Give each provider one spot before showing additional models from the same one.
export function overviewModels(models: PortalModelItem[], type: number | null, limit = 8) {
  const first: PortalModelItem[] = [];
  const rest: PortalModelItem[] = [];
  const seen = new Set<string>();
  for (const model of models) {
    if (type !== null && Number(model.type_id) !== type) continue;
    const key = String(model.provider_id ?? model.provider_name);
    if (seen.has(key)) rest.push(model);
    else {
      seen.add(key);
      first.push(model);
      if (first.length === limit) break;
    }
  }
  return first.concat(rest).slice(0, limit);
}

export type ModelIdentity = Pick<PortalModelItem,
  'model_id' | 'name' | 'mid' | 'original_id' | 'logo' | 'provider_name' | 'provider_name_en' | 'provider_logo' |
  'type_id' | 'type_name' | 'type_name_en' | 'context_length'>;

// Category labels take precedence over incidental matches such as 文本生图.
// Keep "text" available as a model ID prefix (text-embedding, text-to-video).
export function textCategoryFilter(query: string) {
  const key = query.trim().toLowerCase();
  if (key === 'text' || !isTextModelType(key)) return;
  return (model: Pick<ModelIdentity, 'model_id' | 'type_name' | 'type_name_en'>) =>
    model.model_id?.toLowerCase() === key || isTextModelType(model.type_name) || isTextModelType(model.type_name_en);
}

// Exact case wins even if a catalog contains two routes differing only in case.
export function matchingIdentities<T extends ModelIdentity>(models: T[], query: string, limit = Infinity) {
  const original = query.trim();
  const text = original.toLowerCase();
  if (!text) return models;
  const category = textCategoryFilter(text);
  const exact: T[] = [];
  const rest: T[] = [];
  for (const model of models) {
    if (model.model_id === original) exact.unshift(model);
    else if (model.model_id.toLowerCase() === text) exact.push(model);
    else if (rest.length < limit) {
      const matches = category ? category(model) : providerMatches(model, text) ||
        [model.model_id, model.name, model.original_id, model.mid].some(value => value?.toLowerCase().includes(text));
      if (matches) rest.push(model);
    }
  }
  return exact.concat(rest).slice(0, limit);
}

export function searchModels(models: PortalModelItem[], query: string) {
  return query.trim() ? matchingIdentities(models, query, 6) : overviewModels(models, null, 5);
}

export function pickerResults<T extends ModelIdentity, K extends { id: number | string }>(
  models: T[], types: K[], query: string, selectedKind: string,
) {
  // A refresh can remove the active category while the picker remains open.
  const available = new Set(models.map(item => String(item.type_id)));
  const kinds = available.size > 1 ? types.filter(type => available.has(String(type.id))) : [];
  const kind = kinds.some(type => String(type.id) === selectedKind) ? selectedKind : '';
  const results = matchingIdentities(models, query);
  const counts = new Map<string, number>();
  for (const item of results) {
    const id = String(item.type_id);
    counts.set(id, (counts.get(id) ?? 0) + 1);
  }
  const filtered = kind ? results.filter(item => String(item.type_id) === kind) : results;
  return { kind, kinds, results, filtered, counts };
}

export function modelListDestination(key: string, index: number, count: number, page: number) {
  if (!count) return;
  switch (key) {
    case 'ArrowUp': return Math.max(0, index - 1);
    case 'ArrowDown': return Math.min(count - 1, index + 1);
    case 'PageUp': return Math.max(0, index - page);
    case 'PageDown': return Math.min(count - 1, index + page);
    case 'Home': return 0;
    case 'End': return count - 1;
  }
}

export function modelChoices<T extends ModelIdentity & { variants?: T[]; groups?: string[] }>(families: T[], group?: string) {
  const choices = new Map<string, T>();
  for (const family of families) {
    for (const item of family.variants?.length ? family.variants : [family]) {
      if (!item.model_id || choices.has(item.model_id)) continue;
      if (group && group !== 'all' && !item.groups?.includes(group)) continue;
      choices.set(item.model_id, item);
    }
  }
  return Array.from(choices.values());
}

export function isChat(model: PortalModelItem, types: PortalTypeItem[]) {
  const type = types.find(item => item.id === Number(model.type_id));
  return [type?.name, type?.name_en, model.type_name, model.type_name_en]
    .some(isTextModelType);
}
