import { modelModalities, type Modality } from './modelModalities.ts';

type Entry = Parameters<typeof modelModalities>[0] & {
  type_id: string | number;
  provider_id: string | number;
  groups?: string[];
};

export type Selection = {
  type: number | string | null;
  provider: number | string | null;
  group: string;
  input: Modality | null;
  output: Modality | null;
};

// All predicates must hold for the same route. Combining a cheaper price from one
// variant and a capability from another would advertise a nonexistent offer.
export function selectRoutes<T extends Entry & { variants?: T[] }>(
  family: T, selection: Selection, eligible: (variant: T) => boolean,
) {
  const { type, provider, group, input, output } = selection;
  const variants = family.variants?.length ? family.variants : [family];
  return variants.filter(item => {
    if (type != null && String(item.type_id) !== String(type)) return false;
    if (provider != null && String(item.provider_id) !== String(provider)) return false;
    if (group !== 'all' && !item.groups?.includes(group)) return false;
    if (input || output) {
      const { inputs, outputs } = modelModalities(item);
      if (input && !inputs.includes(input)) return false;
      if (output && !outputs.includes(output)) return false;
    }
    return eligible(item);
  });
}

// One representative per medium first. Only use real, selectable catalogue rows.
export function showcase<T extends Pick<Entry, 'type_id' | 'provider_id'>>(items: T[]) {
  const byType = new Map<string, T>();
  const byBrand = new Map<string, T>();
  for (const item of items) {
    const type = String(item.type_id);
    const brand = String(item.provider_id);
    if (!byType.has(type)) byType.set(type, item);
    if (!byBrand.has(brand)) byBrand.set(brand, item);
  }
  return Array.from(new Set([...byType.values(), ...byBrand.values()])).slice(0, 6);
}

// Only compare other priced models in the active type and routing group.
// Exclude every plan already listed above, and give providers equal space.
export function peersFor<T extends Entry & { model_id: string }>(
  choices: T[], plans: T[], eligible: (item: T) => boolean,
) {
  const type = plans[0]?.type_id;
  if (type == null || type === '') return [];
  const displayed = new Set(plans.map(item => item.model_id));
  const peers = choices.filter(item =>
    String(item.type_id) === String(type) && !displayed.has(item.model_id) && eligible(item));
  return Array.from(new Set([...showcase(peers), ...peers])).slice(0, 4);
}

// A direct link to a different group remains readable at base prices. When
// the chosen route belongs to the group, only compare plans it can serve.
export function filterDetailGroup<T extends Entry & { variants?: T[] }>(
  model: T | undefined, group: string | null,
) {
  if (!model?.variants?.length || !group || group === 'all' || !model.variants[0].groups?.includes(group)) return model;
  return { ...model, variants: model.variants.filter(v => v.groups?.includes(group)) };
}

// Preserve small nonzero rates while suppressing floating point noise after
// group multipliers, unit conversion and discounts.
export function marketplaceNumber(locale: string) {
  return new Intl.NumberFormat(locale, {
    useGrouping: false, maximumSignificantDigits: 12,
  }).format;
}
