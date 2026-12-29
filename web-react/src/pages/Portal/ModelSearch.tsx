import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { Modal } from 'antd';
import { Search, X } from 'lucide-react';
import { Link, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { usePortalCraftCopy } from './portalCraftCopy';
import { modelHref, usePortalData, type PortalCatalogSnapshot, type PortalModelItem } from './usePortalData';
import { searchModels, variantsOf } from './catalog';
import CatalogMark from './CatalogMark';
import { localizeClassificationName } from '../../utils/language';
import { modelType } from './requests';

interface SearchProps {
  open: boolean;
  onClose: () => void;
}

export default function ModelSearch({ open, onClose }: SearchProps) {
  const { copy } = usePortalCraftCopy();
  return (
    <Modal open={open} onCancel={onClose} title={copy.nav.searchTrigger}
      footer={null} destroyOnHidden width={560} className="ed-model-search">
      {open && <ModalSearch onClose={onClose} />}
    </Modal>
  );
}

function ModalSearch({ onClose }: Pick<SearchProps, 'onClose'>) {
  const catalog = usePortalData();
  return <CatalogSearch catalog={catalog} onClose={onClose} />;
}

interface CatalogSearchProps {
  catalog: PortalCatalogSnapshot;
  onClose?: () => void;
  onPreview?: (model?: PortalModelItem) => void;
}

export function CatalogSearch({ catalog, onClose, onPreview }: CatalogSearchProps) {
  const inline = !onClose;
  const { copy, lang } = usePortalCraftCopy();
  const { t } = useTranslation();
  const navigate = useNavigate();
  const listId = useId();
  const input = useRef<HTMLInputElement>(null);
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const [expanded, setExpanded] = useState(!inline);
  const models = useMemo(() => variantsOf(catalog.models), [catalog.models]);
  const matches = searchModels(models, query);
  const keyword = query.trim();
  const searchLink = '/home/models?tab=models' + (keyword ? '&q=' + encodeURIComponent(keyword) : '');
  const results = [
    ...matches.map(m => ({
      label: m.name || m.model_id, id: m.model_id, path: modelHref(m), model: m,
    })),
    { label: keyword ? copy.home.try : copy.nav.models, id: '', model: undefined, path: searchLink },
  ];
  const selected = Math.min(results.length - 1, active);
  const preview = expanded && (keyword || selected > 0) ? matches[selected] : undefined;
  useEffect(() => { onPreview?.(preview); }, [onPreview, preview]);
  const close = () => { setExpanded(false); if (!keyword) setActive(0); onClose?.(); };
  useEffect(() => { if (!inline) input.current?.focus(); }, [inline]);

  return (
    <div className={inline ? 'relay-search' : 'ed-find'}
      onBlur={event => { if (inline && !event.currentTarget.contains(event.relatedTarget)) close(); }}>
      <div className="ed-search-input">
        <Search size={inline ? 21 : 18} aria-hidden />
        <input ref={input} id={inline ? 'gateway-search' : undefined} role="combobox"
          autoComplete="off" spellCheck={false} aria-label={copy.nav.searchTrigger}
          aria-controls={expanded ? listId : undefined} aria-expanded={expanded}
          aria-activedescendant={expanded ? listId + selected : undefined}
          placeholder={inline ? copy.home.search : copy.nav.searchPlaceholder} value={query}
          onFocus={() => setExpanded(true)} onClick={() => setExpanded(true)}
          onChange={event => { setQuery(event.target.value); setActive(0); setExpanded(true); }}
          onKeyDown={event => {
            if (event.nativeEvent.isComposing) return;
            if (event.key === 'Escape' && inline) {
              setQuery('');
              setActive(0);
              close();
              input.current?.blur();
            } else if (event.key === 'Enter') {
              close();
              navigate(results[selected].path);
            } else if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
              event.preventDefault();
              setExpanded(true);
              const next = (selected + (event.key === 'ArrowDown' ? 1 : -1) + results.length) % results.length;
              setActive(next);
              document.getElementById(listId + next)?.scrollIntoView({block: 'nearest'});
            }
          }}
        />
        {query ? <button aria-label={t('common.clear', '清空')} type="button"
          onMouseDown={event => event.preventDefault()}
          onClick={() => { setQuery(''); setActive(0); input.current?.focus(); }}><X size={16} /></button>
          : inline && <kbd>{/Mac|iPhone|iPad/.test(navigator.platform) ? '⌘' : 'Ctrl'} K</kbd>}
      </div>
      {expanded && <div className="ed-results">
        {!matches.length && <div className="ed-search-empty" role="status">
          {t(catalog.loading ? 'common.loading' : catalog.unavailable ? 'common.fetch_failed' : 'common.no_data')}
        </div>}
        <div role="listbox" id={listId} aria-label={copy.nav.searchTrigger} aria-busy={catalog.loading}>
          {results.map(({label, path, id, model}, index) => (
            <Link key={path + index} to={path} role="option" aria-selected={selected === index}
              id={listId + index} tabIndex={-1} onMouseMove={() => setActive(index)}
              onMouseDown={event => event.preventDefault()} onClick={close}>
              {model ? <CatalogMark model={model} size={19} /> : <Search size={18} />}
              <span className="ed-result-name">
                <span>{label}</span>
                {id && label !== id && <small>{id}</small>}
              </span>
              {model && <span className="ed-result-kind">
                {localizeClassificationName(modelType(model, catalog.types), lang, t)}
              </span>}
            </Link>
          ))}
        </div>
      </div>}
    </div>
  );
}
