import { useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { CatalogSearch } from './ModelSearch';
import PortalLayout from './PortalLayout';
import Quickstart from './Quickstart';
import ModelIndex from './ModelIndex';
import IntegrationGuide from './IntegrationGuide';
import Atlas from './atlas/Atlas';
import ProviderRail from './ProviderRail';
import { variantsOf } from './catalog';
import { filterShelf, shelvesFor, selectedShelf } from './shelf';
import { usePortalCraftCopy } from './portalCraftCopy';
import { useHomeReturn } from './useHomeReturn';
import { usePortalData, type PortalModelItem } from './usePortalData';
import './gateway.css';

const baseUrl = window.location.origin + '/v1';

function Headline() {
  const { lang, copy: { home } } = usePortalCraftCopy();
  const [first, emphasis, last] = home.headline;
  const space = ['zh', 'zh-TW', 'ja', 'th'].includes(lang) ? '' : ' ';
  return (
    <h1 id="relay-title" lang={lang} key={lang} aria-label={home.headline.filter(Boolean).join(space)}>
      <span>{first}</span>{space}
      <span><em>{emphasis}</em>{emphasis && space}<span>{last}</span></span>
    </h1>
  );
}

export default function PortalHome() {
  const { t } = useTranslation();
  const { copy: { home } } = usePortalCraftCopy();
  const catalog = usePortalData(true);
  const [paused, setPaused] = useState(false);
  const { permissions, setPermissions, preview, setPreview, query, setQuery } =
    useHomeReturn(!catalog.loading && !catalog.unavailable);
  const models = useMemo(() => variantsOf(catalog.models), [catalog.models]);
  const index = useMemo(() => shelvesFor(models, catalog.types), [models, catalog.types]);
  const shelf = useMemo(() => filterShelf(index, query), [index, query]);
  const companies = useMemo(() => {
    const set = new Map<string, PortalModelItem>();
    for (const item of models) {
      const key = String(item.provider_id || item.provider_name || item.provider_name_en || '');
      if (key && !set.has(key)) set.set(key, item);
    }
    return Array.from(set.values());
  }, [models]);
  const [match, setMatch] = useState<PortalModelItem>();
  const [provider, setProvider] = useState<PortalModelItem>();
  const [params, setParams] = useSearchParams();
  const typeId = params.has('type') ? Number(params.get('type')) : null;
  const selected = selectedShelf(shelf, typeId, params.get('model') || '');
  const current = selected.items.find(item => item.model_id === preview) ?? selected.model;
  function choose(type: number | null, id?: string) {
    setPermissions(false);
    setPreview('');
    const next = new URLSearchParams(params);
    if (type === null) next.delete('type');
    else next.set('type', String(type));
    if (id) next.set('model', id);
    else next.delete('model');
    setParams(next, { replace: true, preventScrollReset: true });
  }
  function request(id: string) {
    if (!id) return setPermissions(true);
    if (query && !shelf.all.some(item => item.model_id === id)) setQuery('');
    choose(selected.items.some(item => item.model_id === id) ? selected.type?.id ?? null : null, id);
  }
  return (
    <PortalLayout activeKey="home">
      <section className="ed-wrap relay-hero" aria-labelledby="relay-title">
        <div className="relay-copy">
          <Headline/>
          <CatalogSearch catalog={catalog} onPreview={setMatch}/>
        </div>
        <Atlas models={models} preview={provider || match}
          paused={paused} onPause={() => setPaused(value => !value)}/>
      </section>
      {companies.length > 0 && (
        <div className="ed-wrap relay-ribbon">
          <ProviderRail companies={companies} paused={paused} onPreview={setProvider}/>
        </div>
      )}
      {catalog.loading || catalog.unavailable ?
        <div id="models" role="status" className="relay-empty">
          {t(catalog.loading ? 'common.loading' : 'common.fetch_failed')}
          <Link to="/home/models">{home.directory}</Link>
        </div> : <ModelIndex shelf={shelf} types={catalog.types} selected={selected}
          current={current} onPreview={setPreview} onChoose={choose} query={query} onQuery={setQuery}/>}
      <Quickstart paused={paused} models={models} types={catalog.types} baseUrl={baseUrl}
        selected={current?.model_id ?? ''} permissions={permissions} setSelected={request}/>
      <IntegrationGuide model={current} onAccess={() => request('')}/>
    </PortalLayout>
  );
}
