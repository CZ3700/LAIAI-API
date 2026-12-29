import { useLayoutEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, ChevronRight, Search, X } from 'lucide-react';
import { localizeClassificationName } from '../../utils/language';
import CatalogMark from './CatalogMark';
import CategoryStrip from './CategoryStrip';
import { modelListDestination, pickerResults, type ModelIdentity } from './catalog';
import { usePortalCraftCopy } from './portalCraftCopy';
import PortalDialog from './PortalDialog';
import './modelPicker.css';

type Kind = { id: string | number; name: string; name_en?: string };

interface PickerProps<T extends ModelIdentity> {
  models: T[];
  types: Kind[];
  selected: string;
  price: (model: T) => ReactNode;
  onPick: (model: T) => void;
  onClose: () => void;
}

export default function ModelPicker<T extends ModelIdentity>({
  models, types, selected, price, onPick, onClose,
}: PickerProps<T>) {
  const { t } = useTranslation();
  const { t: market } = useTranslation('model_marketplace');
  const { lang, copy: { home, nav } } = usePortalCraftCopy();
  const [query, setQuery] = useState('');
  const [selectedKind, setKind] = useState('');
  const list = useRef<HTMLDivElement>(null);
  const field = useRef<HTMLInputElement>(null);
  const label = (item: { name?: string; name_en?: string }) => localizeClassificationName(item, lang, t);
  const { kind, kinds, results, filtered, counts } = useMemo(
    () => pickerResults(models, types, query, selectedKind), [models, types, query, selectedKind],
  );
  const title = market('change_model');

  useLayoutEffect(() => {
    if (!list.current) return;
    const active = list.current.querySelector<HTMLElement>('[aria-current=true]');
    list.current.scrollTop = !query && !kind && active
      ? active.offsetTop - (list.current.clientHeight - active.offsetHeight) / 2 : 0;
  }, [kind, query, selected]);

  return (
    <PortalDialog label={title} className="ed-picker" onClose={onClose}>
      <h2>{title}</h2>
      <div className="ed-search-input">
        <Search size={18} aria-hidden />
        <input autoComplete="off" spellCheck="false" ref={field} value={query}
          placeholder={nav.searchPlaceholder} aria-label={nav.searchTrigger}
          onChange={event => setQuery(event.target.value)}
          onKeyDown={event => {
            if (event.nativeEvent.isComposing) return;
            if ((event.key === 'ArrowDown' || event.key === 'ArrowUp') && filtered.length) {
              event.preventDefault();
              const next = event.key === 'ArrowUp' ? filtered.length - 1 : 0;
              list.current?.children[next]?.querySelector('button')?.focus();
            } else if (event.key === 'Enter' && query.trim() && filtered.length) {
              // Closing the dialog restores focus to its opener during keydown.
              // Do not let the same Enter activate that button again.
              event.preventDefault();
              onPick(filtered[0]);
            }
          }}/>
        {query && <button type="button" aria-label={market('clear_search')} onClick={() => {
          setQuery('');
          field.current?.focus();
        }}><X size={16}/></button>}
      </div>
      {kinds.length > 0 && (
        <CategoryStrip className="ed-picker-types" label={home.filter} selected={kind}>
          <button type="button" aria-pressed={!kind} onClick={() => setKind('')}>{home.all}<small>{results.length}</small></button>
          {kinds.map(type => {
            const id = String(type.id);
            return <button type="button" key={id} aria-pressed={id === kind} onClick={() => setKind(id)}>
              {label(type)}<small>{counts.get(id) || 0}</small>
            </button>;
          })}
        </CategoryStrip>
      )}
      <div className="ed-picker-list" ref={list} role="group" aria-label={home.model}>
        {filtered.map((item, index) => {
          const active = item.model_id === selected;
          const provider = label({ name: item.provider_name, name_en: item.provider_name_en });
          const title = item.name || item.model_id;
          return (
            <div key={item.model_id} className="ed-picker-item" aria-current={active || undefined}>
              <CatalogMark model={item} size={22}/>
              <button type="button" onClick={() => onPick(item)} aria-pressed={active}
                onKeyDown={event => {
                  if (event.altKey || event.ctrlKey || event.metaKey || !list.current) return;
                  const row = list.current.children[index] as HTMLElement;
                  const page = Math.max(1, Math.floor(list.current.clientHeight / row.offsetHeight));
                  const next = modelListDestination(event.key, index, filtered.length, page);
                  if (next === undefined) return;
                  event.preventDefault();
                  if (index === 0 && event.key === 'ArrowUp') field.current?.focus();
                  else list.current.children[next]?.querySelector('button')?.focus();
                }}>
                <strong>{title}</strong>
                <span>{[provider, title !== item.model_id && item.model_id].filter(Boolean).join(' · ')}</span>
              </button>
              <div className="ed-picker-price">{price(item)}</div>
              {active ? <Check size={17}/> : <ChevronRight size={16}/>}
            </div>
          );
        })}
        {!filtered.length && <p role="status">{market('no_matching_models')}</p>}
      </div>
    </PortalDialog>
  );
}
