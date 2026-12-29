// For UI preferences only. Some WebViews throw even on reading localStorage.
type StorageLike = Pick<Storage, 'getItem' | 'setItem' | 'removeItem'>;

export function preferenceCache(storage: () => StorageLike): StorageLike {
  const overrides = new Map<string, string | null>();
  function update(key: string, value: string | null) {
    try {
      if (value == null) storage().removeItem(key);
      else storage().setItem(key, value);
      overrides.delete(key);
    } catch {
      overrides.set(key, value);
    }
  }
  return {
    getItem(key) {
      if (overrides.has(key)) return overrides.get(key) ?? null;
      try { return storage().getItem(key); } catch { return null; }
    },
    setItem: update,
    removeItem: key => update(key, null),
  };
}

export const preferences = preferenceCache(() => localStorage);
export const tabPreferences = preferenceCache(() => sessionStorage);
