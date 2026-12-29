import { useEffectEvent, useLayoutEffect, useRef, useState } from 'react';
import { useLocation, useNavigationType } from 'react-router-dom';

interface Visit {
  key: string;
  page: number;
  list: number;
  filters: number;
  expanded: string[];
  focusedRow?: string;
  preview: string;
  query: string;
  permissions: boolean;
}

// Keep the latest reading position for Back, never across reloads or fresh
// visits. Nested scrollers aren't covered by browser history restoration.
let previous: Visit | undefined;

export function useHomeReturn(ready: boolean) {
  const { key, hash } = useLocation();
  const navigation = useNavigationType();
  const [visit] = useState(() => navigation === 'POP' && !hash && previous?.key === key ? previous : undefined);
  const [permissions, setPermissions] = useState(visit?.permissions ?? false);
  const [preview, setPreview] = useState(visit?.preview ?? '');
  const [query, setQuery] = useState(visit?.query ?? '');
  const selection = useEffectEvent(() => ({ permissions, preview, query }));
  const restored = useRef(false);

  useLayoutEffect(() => {
    if (!ready) return;
    const list = document.querySelector<HTMLElement>('.mi-rows');
    const filters = document.querySelector<HTMLElement>('.mi-filters');
    const questions = document.querySelectorAll<HTMLDetailsElement>('.relay-guide details');
    if (visit && !restored.current) {
      restored.current = true;
      for (const item of questions) item.open = visit.expanded.includes(item.id);
      filters?.scrollTo({ left: visit.filters, behavior: 'instant' });
      if (list) list.scrollTop = visit.list;
      if (visit.focusedRow) document.getElementById(visit.focusedRow)?.focus({ preventScroll: true });
      window.scrollTo({ top: visit.page, behavior: 'instant' });
    }
    return () => {
      previous = {
        key, ...selection(), page: window.scrollY,
        list: list?.scrollTop ?? 0, filters: filters?.scrollLeft ?? 0,
        expanded: [...questions].filter(item => item.open).map(item => item.id),
        focusedRow: list?.querySelector('button[aria-haspopup="dialog"][data-active="true"]')?.id,
      };
    };
  }, [ready, visit, key]);

  return { permissions, setPermissions, preview, setPreview, query, setQuery };
}
