import { useEffect, useMemo, useRef, useState } from 'react';
import { Link, useLocation } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { ArrowRight, ChevronDown } from 'lucide-react';
import { localizeClassificationName } from '../../utils/language';
import CatalogMark from './CatalogMark';
import ModelRate from './ModelRate';
import { variantsOf } from './catalog';
import { directoryFor, selectedShelf, shelvesFor } from './shelf';
import { usePortalCraftCopy } from './portalCraftCopy';
import { modelHref, usePortalData } from './usePortalData';
import './modelsNav.css';

// Fetch only while the menu is in use. This shares the public catalog cache
// with search and the home page, even on pages that have no catalog of their own.
function ModelsPanel() {
  const { t } = useTranslation();
  const { lang, copy: { home } } = usePortalCraftCopy();
  const catalog = usePortalData();
  const [filter, setFilter] = useState<number | null>(null);
  const shelf = useMemo(() => shelvesFor(variantsOf(catalog.models), catalog.types), [catalog.models, catalog.types]);
  const { items, type } = selectedShelf(shelf, filter, '');
  const groups = [{ id: null, label: home.all, count: shelf.all.length }, ...shelf.categories.map(group => ({
    id: group.type.id, label: localizeClassificationName(group.type, lang, t), count: group.items.length,
  }))];
  const intent = useRef(0);
  function cancel() {
    window.clearTimeout(intent.current);
  }
  useEffect(() => cancel, []);

  return (
    <div className="ed-directory" id="ed-directory">
      <div className="ed-directory-main">
        <div className="ed-directory-kinds" role="group" aria-label={home.filter}>
          {groups.map(group => (
            <button type="button" key={group.id ?? 'all'} aria-pressed={group.id === (type?.id ?? null)}
              onPointerEnter={event => {
                if (event.pointerType === 'mouse') intent.current = window.setTimeout(() => setFilter(group.id), 110);
              }} onPointerLeave={cancel}
              onClick={() => { cancel(); setFilter(group.id); }}>
              {group.label}<small>{group.count}</small>
            </button>
          ))}
        </div>
        <div className="ed-directory-results">
          <div className="ed-directory-heading">{home.model}<span>{home.price}</span></div>
          <ul key={type?.id ?? 'all'} aria-busy={catalog.loading}>
            {!items.length && <li role="status">{t(catalog.loading ? 'common.loading' :
              catalog.unavailable ? 'common.fetch_failed' : 'common.no_data')}</li>}
            {items.map(item => (
              <li key={item.model_id}>
                <Link className="ed-directory-model" to={modelHref(item, 'pricing')} title={item.model_id}>
                  <CatalogMark model={item} size={21}/>
                  <span className="ed-directory-name">{item.name || item.model_id}</span>
                  <ModelRate model={item}/>
                </Link>
                <Link className="ed-directory-api" to={modelHref(item, 'api')}
                  aria-label={home.apiDetails + ' · ' + item.model_id}>
                  API
                </Link>
              </li>
            ))}
          </ul>
        </div>
      </div>
      <div className="ed-directory-foot">
        <small>{home.terms}</small>
        <Link to={directoryFor(type)}>{home.directory}<ArrowRight size={15} aria-hidden/></Link>
      </div>
    </div>
  );
}

export default function ModelsNav({ to, active }: { to: string; active: boolean }) {
  const { copy } = usePortalCraftCopy();
  const location = useLocation();
  const [open, setOpen] = useState(false);
  const holder = useRef<HTMLDivElement>(null);
  const toggle = useRef<HTMLButtonElement>(null);
  const timer = useRef(0);
  const focusPanel = useRef(false);
  function show(value: boolean) {
    window.clearTimeout(timer.current);
    if (!value) focusPanel.current = false;
    setOpen(value);
  }
  function schedule(value: boolean) {
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setOpen(value), value ? 185 : 150);
  }

  useEffect(() => {
    show(false);
    // Scrolling across the hover delay must also cancel a pending open.
    function scroll() { show(false); }
    window.addEventListener('scroll', scroll, { passive: true });
    return () => {
      window.clearTimeout(timer.current);
      window.removeEventListener('scroll', scroll);
    };
  }, [location.key]);

  useEffect(() => {
    if (!open) return;
    if (focusPanel.current) holder.current?.querySelector<HTMLButtonElement>('[aria-pressed=true]')?.focus({ preventScroll: true });
    focusPanel.current = false;

    function outside(event: Event) {
      if (!holder.current?.contains(event.target as Node)) show(false);
    }
    function dismiss(event: KeyboardEvent) {
      if (event.key !== 'Escape') return;
      if (holder.current?.contains(document.activeElement)) toggle.current?.focus({ preventScroll: true });
      show(false);
    }
    document.addEventListener('pointerdown', outside);
    document.addEventListener('focusin', outside);
    document.addEventListener('keydown', dismiss);
    return () => {
      document.removeEventListener('pointerdown', outside);
      document.removeEventListener('focusin', outside);
      document.removeEventListener('keydown', dismiss);
    };
  }, [open]);

  return (
    <div className="ed-models-nav" ref={holder}
      onPointerEnter={() => window.clearTimeout(timer.current)}
      onPointerLeave={event => {
        if (event.pointerType === 'mouse' && !holder.current?.querySelector(':focus-visible')) schedule(false);
      }}
      onKeyDown={event => {
        if (event.key !== 'ArrowDown' || (event.target !== toggle.current && event.target !== holder.current?.firstChild)) return;
        event.preventDefault();
        if (open) holder.current?.querySelector<HTMLButtonElement>('[aria-pressed=true]')?.focus();
        else { focusPanel.current = true; show(true); }
      }}>
      <Link to={to} className="ed-nav-link" aria-current={active ? 'page' : undefined}
        onPointerEnter={event => { if (event.pointerType === 'mouse' && !open) schedule(true); }}
        onClick={() => show(false)}>{copy.nav.models}</Link>
      <button type="button" className="ed-directory-toggle" ref={toggle}
        onPointerEnter={() => window.clearTimeout(timer.current)}
        aria-controls={open ? 'ed-directory' : undefined} aria-expanded={open} aria-label={copy.home.filter}
        onClick={() => show(!open)}><ChevronDown size={13} aria-hidden/></button>
      {open && <ModelsPanel/>}
    </div>
  );
}
