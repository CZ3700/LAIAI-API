import { useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronLeft, ChevronRight } from 'lucide-react';
import './categoryStrip.css';

// A translated category can be wider than the remaining space. Keep native
// touch scrolling, and offer a way past either edge with a mouse or keyboard.
export default function CategoryStrip({ className, label, selected, children }: {
  className: string; label: string; selected: number | string | null; children: ReactNode;
}) {
  const { t } = useTranslation();
  const strip = useRef<HTMLDivElement>(null);
  const [before, setBefore] = useState(false);
  const [after, setAfter] = useState(false);
  useLayoutEffect(() => {
    const el = strip.current!;
    function measure() {
      setBefore(el.scrollLeft > 1);
      setAfter(el.scrollWidth - el.clientWidth - el.scrollLeft > 1);
    }
    // A deep link or a language switch can leave the active label under the
    // edge fade. Reveal it on selection/resize, never during a manual swipe.
    function revealSelection() {
      const active = el.querySelector('[aria-pressed=true]');
      if (active && el.scrollWidth > el.clientWidth) {
        const bounds = el.getBoundingClientRect();
        const item = active.getBoundingClientRect();
        const margin = 40;
        const start = item.left - bounds.left - margin;
        const end = item.right - bounds.right + margin;
        if (start < 0 || end > 0) el.scrollBy({ left: start < 0 ? start : end });
      }
      measure();
    }
    revealSelection();
    const observer = new ResizeObserver(revealSelection);
    observer.observe(el);
    observer.observe(el.firstElementChild!);
    el.addEventListener('scroll', measure, { passive: true });
    return () => {
      observer.disconnect();
      el.removeEventListener('scroll', measure);
    };
  }, [selected, label]);

  function scroll(direction: number) {
    const el = strip.current!;
    el.scrollBy({ left: direction * el.clientWidth * .75 });
  }

  return (
    <div className="ed-categories" data-before={before} data-after={after}>
      {before && <button type="button" className="ed-edge" onClick={() => scroll(-1)}
        aria-label={label + ' · ' + t('common.prev')}><ChevronLeft size={16}/></button>}
      <div role="group" aria-label={label} className={className} ref={strip}>
        <div className="ed-category-track">{children}</div>
      </div>
      {after && <button type="button" className="ed-edge" onClick={() => scroll(1)}
        aria-label={label + ' · ' + t('common.next')}><ChevronRight size={16}/></button>}
    </div>
  );
}
