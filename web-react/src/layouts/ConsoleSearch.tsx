import { Fragment, useEffect, useId, useRef, useState } from 'react';
import { Button, Modal } from 'antd';
import { CornerDownLeft, Search, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import type { Destination } from './consoleNavigation';

const shortcut = /Mac|iPhone|iPad/.test(navigator.platform) ? '⌘ K' : 'Ctrl K';

interface SearchProps {
  pages: Destination[];
  currentKey?: string;
  onSelect: (key: string) => void;
}

export default function ConsoleSearch({ pages, currentKey, onSelect }: SearchProps) {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [index, setIndex] = useState(0);
  const input = useRef<HTMLInputElement>(null);
  const listId = useId();
  const label = t('menu.search_pages', '搜索页面');
  const search = query.trim().normalize('NFKC').toLowerCase();
  const words = search.split(/\s+/);
  const results = pages.filter(page => {
    const aliases = page.key.endsWith('/apikeys') ? 'token api key' : '';
    const text = `${page.label} ${page.key} ${page.section || ''} ${page.keywords || ''} ${aliases}`.normalize('NFKC').toLowerCase();
    return words.every(word => text.includes(word));
  });

  useEffect(() => {
    if (!open) return;
    const frame = requestAnimationFrame(() => input.current?.focus());
    return () => cancelAnimationFrame(frame);
  }, [open]);

  useEffect(() => {
    const onShortcut = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.altKey || event.shiftKey) return;
      if (!(event.metaKey || event.ctrlKey) || event.key.toLowerCase() !== 'k') return;
      if (!open && event.target instanceof Element && event.target.closest('[role="dialog"], [contenteditable="true"]')) return;
      event.preventDefault();
      if (!event.repeat) setOpen(!open);
    };
    window.addEventListener('keydown', onShortcut);
    return () => window.removeEventListener('keydown', onShortcut);
  }, [open]);

  function changeQuery(value: string) {
    setQuery(value);
    setIndex(0);
    document.getElementById(listId)?.scrollTo(0, 0);
  }

  function select(key: string) {
    setOpen(false);
    onSelect(key);
  }

  return (
    <>
      <button
        type="button"
        className="console-search-trigger"
        aria-label={label}
        aria-haspopup="dialog"
        aria-keyshortcuts="Meta+k Control+k"
        onClick={() => setOpen(true)}
      >
        <Search size={16} />
        <span>{label}</span>
        <kbd>{shortcut}</kbd>
      </button>
      <Modal
        open={open}
        width={540}
        title={<span className="sr-only">{label}</span>}
        styles={{
          container: { padding: 0, borderRadius: 14 },
          header: { margin: 0 },
          wrapper: { paddingTop: 'min(12dvh, 96px)' },
        }}
        style={{ top: 0 }}
        footer={null}
        closable={false}
        destroyOnHidden
        onCancel={() => setOpen(false)}
        afterClose={() => {
          setQuery('');
          setIndex(0);
        }}
      >
        <div className="console-search-field">
          <Search size={19} />
          <input
            ref={input}
            role="combobox"
            aria-label={label}
            aria-autocomplete="list"
            aria-controls={listId}
            aria-expanded={open}
            aria-activedescendant={results[index] ? `${listId}-${index}` : undefined}
            placeholder={label}
            value={query}
            onChange={event => changeQuery(event.target.value)}
            onKeyDown={event => {
              if (event.nativeEvent.isComposing || !results.length) return;
              if (event.key === 'Enter' && results[index]) {
                event.preventDefault();
                select(results[index].key);
              }
              if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
                event.preventDefault();
                const delta = event.key === 'ArrowDown' ? 1 : -1;
                const next = (index + delta + results.length) % results.length;
                setIndex(next);
                document.getElementById(`${listId}-${next}`)?.scrollIntoView({ block: 'nearest' });
              }
            }}
          />
          <button type="button" aria-label={t('common.close')} className="console-icon" onClick={() => setOpen(false)}>
            <X size={17} />
          </button>
        </div>
        <div id={listId} role="listbox" aria-label={label} className="console-search-results">
          {results.map((page, pos) => (
            <Fragment key={page.key}>
              {!search && page.section && page.section !== results[pos - 1]?.section && (
                <div className="console-search-section" aria-hidden>{page.section}</div>
              )}
              <div
                id={`${listId}-${pos}`}
                role="option"
                aria-label={[page.section, page.label].filter(Boolean).join(' / ')}
                aria-current={page.key === currentKey ? 'page' : undefined}
                aria-selected={index === pos}
                onMouseMove={() => setIndex(pos)}
                onClick={() => select(page.key)}
              >
                {page.icon}
                <span>{page.label}</span>
                {search && page.section && <small>{page.section}</small>}
                {pos === index && <CornerDownLeft />}
              </div>
            </Fragment>
          ))}
        </div>
        {!results.length && (
          <div className="console-search-empty">
            <div role="status">{t('menu.no_results', '未找到匹配的页面')}</div>
            {search && (
              <Button type="link" onClick={() => {
                changeQuery('');
                input.current?.focus();
              }}>
                {t('common.clear')}
              </Button>
            )}
          </div>
        )}
      </Modal>
    </>
  );
}
