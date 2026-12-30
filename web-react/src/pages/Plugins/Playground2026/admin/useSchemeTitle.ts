import { useTranslation } from 'react-i18next';
import originals from '../presets/locales/zh.json';
import type { Scheme } from './settings';

// Localize the display label only. The editor must round-trip the stored name verbatim.
export function useSchemeTitle() {
  const { t } = useTranslation('studio');
  return (scheme: Scheme) => {
    const key = scheme.id.replaceAll('.', '_') as keyof typeof originals;
    if (!scheme.is_system || originals[key] !== scheme.name) return scheme.name;
    return t('presets.' + key, { defaultValue: scheme.name });
  };
}
