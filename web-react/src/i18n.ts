import i18n, { type BackendModule, type Resource, type ResourceLanguage } from 'i18next';
import { initReactI18next } from 'react-i18next';
import { getUserLanguagePreference, normalizeLanguage, resolveContentLang, uiLanguages } from './utils/language';

// Keep the initial site languages synchronous. Other dictionaries load together
// on demand so a menu change cannot leave plugins in the previous language.
type Dictionary = ResourceLanguage;
const bundled = import.meta.glob<Dictionary>([
  './locales/{zh,zh-TW,en}.json',
  './pages/Plugins/*/locales/{zh,zh-TW,en}.json',
], { eager: true, import: 'default' });
const deferred = import.meta.glob<Dictionary>([
  './locales/{es,pt,ja,ko,th,vi}.json',
  './pages/Plugins/*/locales/{es,pt,ja,ko,th,vi}.json',
], { import: 'default' });

// Only authenticated routes request the console namespace. Keep operational
// forms and validation messages out of the public site's first load.
const consolePacks = import.meta.glob<Dictionary>([
  './pages/{Admin,Channels,Logs,Models,Shared}/locales/*.json',
  './pages/Admin/Marketing/locales/*.json',
], { import: 'default' });

const studioPacks = import.meta.glob<Dictionary>(
  './pages/Plugins/Playground2026/*/locales/*.json', { import: 'default' },
);

async function loadSections(lang: string, packs: typeof consolePacks, prefix = '') {
  const modules = Object.entries(packs).filter(([path]) => path.endsWith('/' + lang + '.json'));
  const entries = await Promise.all(modules.map(async ([path, load]) => {
    const section = path.split('/').slice(-3)[0].toLowerCase();
    return [prefix + section, await load()] as const;
  }));
  return Object.fromEntries(entries);
}

function compose(lang: string, modules: Record<string, Dictionary>): ResourceLanguage {
  const main = modules['./locales/' + lang + '.json'] || {};
  const docs_api = modules['./pages/Plugins/DocsApi/locales/' + lang + '.json'] || {};
  const model_marketplace = modules['./pages/Plugins/ModelMarketplace/locales/' + lang + '.json'] || {};
  const translation = { ...main, ...docs_api, ...model_marketplace };
  return { translation, docs_api, model_marketplace };
}

const traditional = compose('zh-TW', bundled);
export const resources: Resource = {
  zh: compose('zh', bundled), zhTW: traditional, 'zh-TW': traditional, en: compose('en', bundled),
};
const pending = new Map<string, Promise<ResourceLanguage>>();

async function loadPack(lang: string) {
  const entries = Object.entries(deferred).filter(([path]) => path.endsWith('/' + lang + '.json'));
  const modules = await Promise.all(entries.map(async ([path, load]) => [path, await load()]));
  return compose(lang, Object.fromEntries(modules));
}

const backend: BackendModule = {
  type: 'backend',
  init() {},
  read(language, namespace, done) {
    const code = resolveContentLang(language);
    if (namespace === 'console' || namespace === 'studio') {
      const sections = namespace === 'studio'
        ? loadSections(code, studioPacks)
        : loadSections(code, consolePacks, 'ui_');
      sections.then(data => done(null, data)).catch(error => done(error, true));
      return;
    }
    const pack = pending.get(code) || loadPack(code);
    pending.set(code, pack);
    pack.then(data => done(null, data[namespace] || {})).catch(error => {
      pending.delete(code);
      done(error, true);
    });
  },
};

const initial = getUserLanguagePreference() || navigator.language;

i18n.use(backend).use(initReactI18next).init({
  resources,
  partialBundledLanguages: true,
  lng: normalizeLanguage(initial),
  fallbackLng: { zhTW: ['zh'], 'zh-TW': ['zh'], zh: [], default: ['en'] },
  supportedLngs: [...uiLanguages, 'zhTW'],
  ns: ['translation', 'docs_api', 'model_marketplace'],
  defaultNS: 'translation',
  fallbackNS: 'console',
  interpolation: { escapeValue: false },
});

export default i18n;
