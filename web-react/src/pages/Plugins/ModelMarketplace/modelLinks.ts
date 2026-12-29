interface LinkModel {
  model_id: string;
  original_id?: string;
  id: number | string;
  mid?: string;
  name?: string;
}

// Use all modalities instead of the user's default tab, which may be
// unrelated to the model that opened the log viewer.
export function modelLogsHref(id?: string) {
  return id ? '/logs/all?' + new URLSearchParams({ model: id }) : '/logs';
}

export function modelLinkParams(current: URLSearchParams, model: LinkModel | null) {
  const next = new URLSearchParams(current);
  if (model) next.set('model', model.model_id || model.original_id || model.mid || String(model.id));
  else next.delete('model');
  return next;
}

export function resolveModelLink<T extends LinkModel & { variants?: T[] }>(
  raw: string | null,
  grouped: T[],
  flat: T[],
): { model: T; selectedVariantId?: string } | null {
  if (!raw?.trim()) return null;
  const keyword = raw.trim().toLowerCase();
  const matches = (value?: string | number) => value?.toString().toLowerCase() === keyword;

  function find(test: (item: T) => boolean, legacy = false) {
    for (const family of grouped) {
      // 旧链接可能只指定整个系列，不替用户选择其中一个方案。
      if (legacy && matches(family.original_id)) return { model: family };
      const variant = family.variants?.find(test);
      if (variant && family.variants && family.variants.length > 1) {
        return {
          model: {
            ...family,
            ...variant,
            variants: [variant, ...family.variants.filter(item => item !== variant)],
          },
          selectedVariantId: variant.model_id,
        };
      }
      if (variant || test(family)) return { model: family };
    }
    const model = flat.find(test);
    return model ? { model } : null;
  }

  // 型号区分大小写。完整查完所有具体型号，才能回退到旧版的名称和别名。
  return find(item => item.model_id === raw)
    ?? find(item => matches(item.model_id))
    ?? find(item => [item.id, item.mid, item.name, item.original_id].some(matches), true);
}
