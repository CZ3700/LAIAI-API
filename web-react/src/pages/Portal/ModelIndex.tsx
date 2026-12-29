import { useEffect, useLayoutEffect, useRef, useState, type KeyboardEvent } from 'react';
import { Grid } from 'antd';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { ArrowDown, ArrowRight, Check, Copy, ListFilter, Pin, Search, X } from 'lucide-react';
import { localizeClassificationName } from '../../utils/language';
import { FormatIcon } from '../Plugins/ModelMarketplace/ModelFormats';
import { modelModalities, type Modality } from '../Plugins/ModelMarketplace/modelModalities';
import CatalogMark from './CatalogMark';
import CategoryStrip from './CategoryStrip';
import { modelListDestination } from './catalog';
import OceanPrint from './atlas/OceanPrint';
import ModelRate from './ModelRate';
import { focusExample } from './focusExample';
import PortalDialog from './PortalDialog';
import { usePortalCraftCopy } from './portalCraftCopy';
import { useCopyFeedback } from './useCopyFeedback';
import { modelType } from './requests';
import { descriptionFor } from '../Plugins/ModelMarketplace/modelDescriptions';
import { directoryFor, type selectedShelf, type Shelf } from './shelf';
import { modelHref, type PortalModelItem, type PortalTypeItem } from './usePortalData';
import './modelIndex.css';

interface Props {
  shelf: Shelf;
  types: PortalTypeItem[];
  selected: ReturnType<typeof selectedShelf>;
  current?: PortalModelItem;
  query: string;
  onQuery: (value: string) => void;
  onPreview: (id: string) => void;
  onChoose: (type: number | null, id?: string) => void;
}

function Formats({ formats, label }: { formats: Modality[]; label: string }) {
  const { t } = useTranslation('model_marketplace');
  if (!formats.length) return null;
  return (
    <span className="mi-formats" aria-label={label} role="group">
      {formats.map(format => <span key={format}><FormatIcon format={format}/>{t('format_' + format)}</span>)}
    </span>
  );
}

function ModelSheet({ model, types, plate, onExample }: {
  model: PortalModelItem; types: PortalTypeItem[]; plate?: number; onExample: () => void;
}) {
  const { lang, copy: { home } } = usePortalCraftCopy();
  const { t } = useTranslation();
  const { t: market } = useTranslation('model_marketplace');
  const { feedback, copyValue } = useCopyFeedback();
  const id = model.model_id;
  const copied = feedback?.key === id && feedback.success;
  const type = modelType(model, types);
  const provider = localizeClassificationName({name: model.provider_name, name_en: model.provider_name_en}, lang, t);
  const description = descriptionFor(model, lang);
  const { inputs, outputs } = modelModalities({ ...model, type_name: type.name, type_name_en: type.name_en });
  const textOnly = plate == null && inputs.length === 1 && inputs[0] === 'text'
    && outputs.length === 1 && outputs[0] === 'text';
  const href = modelHref(model, 'pricing');
  const providerURL = model.provider_id == null ? null : directoryFor() + '&provider=' + encodeURIComponent(model.provider_id);
  const copyLabel = copied ? home.copied : market('copy_model_id');

  return (
    <article className="mi-sheet" id="model-sheet">
      {plate != null && <div className="mi-art"><OceanPrint key={plate} plate={plate}/></div>}
      <div className="mi-meta">
        <div className="mi-subline">
          {plate == null && <CatalogMark model={model} size={23}/>}
          {provider && (providerURL ?
            <Link to={providerURL} aria-label={home.provider + ' · ' + provider}>{provider}</Link>
            : <span>{provider}</span>)}
          <div className="mi-io" data-compact={textOnly}>
            {textOnly ? localizeClassificationName(type, lang, t) : (
              <>
                <Formats formats={inputs} label={market('input')}/>
                {!!inputs.length && !!outputs.length && <ArrowRight size={15} aria-hidden />}
                <Formats formats={outputs} label={market('output')}/>
              </>
            )}
            {!!model.context_length && model.context_length > 0 &&
              <span title={market('context_window')}>{market('context_window')} {model.context_length.toLocaleString(lang)}</span>}
          </div>
        </div>
        <div className="mi-title">
          <h2><Link to={href}>{model.name || id}</Link></h2>
          <button type="button" className="mi-id" onClick={() => copyValue(id,id)}
            title={copyLabel} aria-label={copyLabel + ' · ' + id}>
            {model.name !== id && <code>{id}</code>}
            {copied ? <Check size={15}/> : <Copy size={15}/>}
          </button>
        </div>
        {feedback?.key === id && !feedback.success && <small role="status">{home.failed}</small>}
        {description && <p className="mi-summary">{description}</p>}
        <div className="mi-actions">
          <ModelRate model={model} label/>
          <Link to={href} className="mi-more">{market('model_details')}</Link>
          <button type="button" className="ed-btn-primary" onClick={onExample}>{home.example}<ArrowDown size={15}/></button>
        </div>
      </div>
    </article>
  );
}

export default function ModelIndex({ shelf, types, selected, current, query, onQuery, onPreview, onChoose }: Props) {
  const { lang, copy: { home, nav } } = usePortalCraftCopy();
  const { t } = useTranslation();
  const { t: market } = useTranslation('model_marketplace');
  const mobile = !Grid.useBreakpoint().md;
  const { type, items, model } = selected;
  const typeId = type?.id ?? null;
  const [pinnedId, setPinnedId] = useState('');
  const [dialogId, setDialogId] = useState('');
  const [filterOpen, setFilterOpen] = useState(false);
  const field = useRef<HTMLInputElement>(null);
  const filterToggle = useRef<HTMLButtonElement>(null);
  const expanded = filterOpen || !!query;
  const single = !mobile && items.length === 1;
  const pinned = !mobile && model?.model_id === pinnedId;
  const open = mobile && model?.model_id === dialogId;
  const intent = useRef(0);
  const wasMobile = useRef(mobile);
  const list = useRef<HTMLDivElement>(null);
  const localName = (item: {name?: string; name_en?: string}) => localizeClassificationName(item, lang, t);

  function cancelIntent() {
    window.clearTimeout(intent.current);
    intent.current = 0;
  }

  useLayoutEffect(() => {
    if (filterOpen && mobile) field.current?.focus({ preventScroll: true });
  }, [filterOpen, mobile]);

  useEffect(() => {
    setPinnedId('');
    setDialogId('');
    if (mobile && !wasMobile.current) onPreview('');
    wasMobile.current = mobile;
    return cancelIntent;
  }, [typeId, mobile, onPreview]);

  useEffect(() => {
    // A refreshed catalog may remove a route or change the selection.
    setPinnedId(id => id === model?.model_id ? id : '');
    setDialogId(id => id === model?.model_id ? id : '');
    return cancelIntent;
  }, [model]);

  // A choice in the API example can be outside the visible range. Move only
  // the list, never the page or the pointer's temporary preview.
  useLayoutEffect(() => {
    const el = list.current;
    if (!el || !model) return;
    const row = el.children[items.indexOf(model)] as HTMLButtonElement;
    if (!row) return;
    // Leave a partly visible row where the user tapped it.
    if (row.offsetTop + row.offsetHeight <= el.scrollTop) el.scrollTop = row.offsetTop;
    else if (row.offsetTop >= el.scrollTop + el.clientHeight) {
      el.scrollTop = row.offsetTop + row.offsetHeight - el.clientHeight;
    }
  }, [items, model]);

  function select(item: PortalModelItem) {
    cancelIntent();
    if (mobile) setDialogId(item.model_id);
    else setPinnedId(pinnedId === item.model_id ? '' : item.model_id);
    onChoose(typeId, item.model_id);
  }

  function resetList() {
    cancelIntent();
    setPinnedId('');
    if (list.current) list.current.scrollTop = 0;
  }

  function switchType(value: number | null) {
    resetList();
    onChoose(value);
  }

  function filter(value: string) {
    resetList();
    onPreview('');
    onQuery(value);
  }

  function closeFilter() {
    filter('');
    setFilterOpen(false);
    (mobile ? filterToggle : field).current?.focus({ preventScroll: true });
  }

  function findKey(event: KeyboardEvent<HTMLInputElement>) {
    if (event.nativeEvent.isComposing) return;
    if (event.key === 'Escape') {
      event.preventDefault();
      closeFilter();
    } else if ((event.key === 'ArrowDown' || event.key === 'Enter') && items.length) {
      event.preventDefault();
      if (single) {
        document.querySelector<HTMLElement>('#model-sheet h2 a')?.focus();
        return;
      }
      list.current?.querySelector('button')?.focus();
      if (event.key === 'Enter') select(items[0]);
    }
  }

  function showExample() {
    if (!current) return;
    setDialogId('');
    setPinnedId(current.model_id);
    onChoose(typeId, current.model_id);
    focusExample(mobile);
  }

  function navigate(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    if (event.altKey || event.ctrlKey || event.metaKey || !list.current) return;
    const page = Math.max(1, Math.floor(list.current.clientHeight / event.currentTarget.offsetHeight));
    const next = modelListDestination(event.key, index, items.length, page);
    if (next === undefined) return;
    event.preventDefault();
    const row = list.current.children[next] as HTMLButtonElement;
    row.focus();
  }

  return (
    <section className="ed-wrap model-index" id="models" aria-label={home.directory} tabIndex={-1}>
      <header className="mi-head">
        <div className="mi-types">
          <CategoryStrip className="mi-filters" label={home.filter} selected={typeId}>
            <button type="button" aria-pressed={type === null} onClick={() => switchType(null)}>
              {home.all}<small>{shelf.all.length}</small>
            </button>
            {shelf.categories.map(({type: entry, items: group}) => (
              <button type="button" key={entry.id} aria-pressed={entry.id === typeId} onClick={() => switchType(entry.id)}>
                {localName(entry)}<small>{group.length}</small>
              </button>
            ))}
          </CategoryStrip>
          <button type="button" ref={filterToggle} className="mi-toggle" aria-expanded={expanded}
            aria-controls="model-filter" aria-label={home.search} onClick={() => expanded ? closeFilter() : setFilterOpen(true)}>
            <ListFilter size={18}/>
          </button>
        </div>
        <div className="mi-find" data-open={expanded} id="model-filter">
          <Search size={16} aria-hidden/>
          <input ref={field} autoComplete="off" spellCheck={false} enterKeyHint="search"
            aria-label={nav.searchPlaceholder} placeholder={home.search} value={query} onKeyDown={findKey}
            onChange={event => filter(event.target.value)}/>
          {query && <button type="button" aria-label={market('clear_search')} onClick={() => {
            filter('');
            if (mobile) setFilterOpen(true);
            field.current?.focus({ preventScroll: true });
          }}><X size={16}/></button>}
        </div>
        <Link className="mi-pricing" to={directoryFor(type, query)}>{home.directory}</Link>
      </header>
      {!current ? (
        <div className="mi-empty" role="status">
          {query.trim() ? market('no_matching_models') : t('common.no_data')}
          {query.trim() && (shelf.all.length
            ? <button type="button" onClick={() => switchType(null)}>{home.all} ({shelf.all.length})</button>
            : <button type="button" onClick={closeFilter}>{market('clear_search')}</button>)}
        </div>
      ) : (
        <div className="mi-browser" data-short={items.length <= 3} data-single={single}>
          <div className="mi-list" hidden={single}>
            <div role="group" aria-label={home.model} className="mi-rows" ref={list}
              onScroll={cancelIntent} onPointerLeave={cancelIntent}>
              {items.map((item, index) => {
                const name = item.name?.trim() || item.model_id;
                const provider = localName({name:item.provider_name, name_en:item.provider_name_en});
                const kind = !type && localName(modelType(item, types));
                const locked = pinned && item === model;
                return (
                  <button key={item.model_id} type="button" className="mi-row" title={item.model_id}
                    id={'mi-row-' + item.model_id}
                    data-active={(!mobile || open) && item === current}
                    aria-pressed={mobile ? undefined : locked}
                    aria-haspopup={mobile ? 'dialog' : undefined}
                    aria-controls={mobile ? undefined : 'model-sheet'}
                    onPointerMove={event => {
                      // Scrolling past a stationary mouse must not select successive rows.
                      if (mobile || pinned || event.pointerType !== 'mouse' || intent.current || item === current) return;
                      intent.current = window.setTimeout(() => {
                        intent.current = 0;
                        onPreview(item.model_id);
                      }, 160);
                    }}
                    onPointerLeave={cancelIntent}
                    onKeyDown={event => navigate(event, index)}
                    onFocus={event => {
                      if (!mobile && !pinned && event.currentTarget.matches(':focus-visible')) onPreview(item.model_id);
                    }}
                    onClick={() => select(item)}>
                    <span className="mi-mark" aria-hidden="true"><CatalogMark model={item} size={24} /></span>
                    <span className="mi-name">
                      <strong>{name}</strong>
                      <small>{[provider, kind].filter(Boolean).join(' · ') || item.model_id}</small>
                    </span>
                    <ModelRate model={item}/>
                    {!mobile && (locked ? <Pin className="mi-arrow" size={15}/> : <ArrowRight className="mi-arrow" size={16}/>)}
                  </button>
                );
              })}
            </div>
          </div>
          {!mobile && <ModelSheet model={current} types={types} plate={shelf.plates.get(current.model_id)}
            onExample={showExample}/>}
          {open && (
            <PortalDialog label={current.name || current.model_id} onClose={() => setDialogId('')}>
              <ModelSheet model={current} types={types} onExample={showExample}/>
            </PortalDialog>
          )}
        </div>
      )}
      {!!current && <p className="mi-terms">{home.price} · {home.terms}</p>}
    </section>
  );
}
