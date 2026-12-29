import { useLayoutEffect, useRef, useState, type CSSProperties } from 'react';
import { Link } from 'react-router-dom';
import CatalogMark from './CatalogMark';
import { resolveBrandKey } from './brandIcons';
import { usePortalCraftCopy } from './portalCraftCopy';
import { modelBrand, type PortalModelItem } from './usePortalData';
import './providerRail.css';

interface Props {
  companies: PortalModelItem[];
  paused: boolean;
  onPreview: (model?: PortalModelItem) => void;
}

const stepMs = 3600;

// Fallback vectors inherit currentColor.
// Catalog images, including custom provider artwork, keep their own palette.
const brandInk: Record<string, string> = {
  claude: '#d97757', gemini: '#3186ff', deepseek: '#4d6bfe',
  seedance: '#3c8cff', doubao: '#8561ff', qwen: '#615ced', wan: '#ff6a00',
  minimax: '#eb3a65', kimi: '#1783ff', glm: '#3859ff',
};

export default function ProviderRail({ companies, paused, onPreview }: Props) {
  const { copy: { home }, lang } = usePortalCraftCopy();
  const track = useRef<HTMLDivElement>(null);
  const drag = useRef({ id: -1, x: 0, time: 0, step: 0, moved: false });
  const [extra, setExtra] = useState(0);
  const count = companies.length;
  const scrolling = count > 1 && extra > 0;

  // Extend the strip by one viewport so the loop joins at exactly one catalog length.
  useLayoutEffect(() => {
    const first = track.current?.firstElementChild;
    const viewport = track.current?.parentElement;
    if (!first || !viewport || count < 2) return;
    const measure = () => {
      const pitch = parseFloat(getComputedStyle(viewport).getPropertyValue('--min-pitch'));
      // A short catalog should not repeat the same providers to fill the screen.
      setExtra(first.clientWidth && count * pitch > viewport.clientWidth
        ? Math.ceil(viewport.clientWidth / first.clientWidth) : 0);
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(first);
    observer.observe(viewport);
    return () => observer.disconnect();
  }, [companies]);

  return (
    <div className="provider-rail" data-paused={paused} data-scroll={scrolling}
      onDragStart={event => event.preventDefault()}
      onMouseDown={event => { if (event.button === 0) event.preventDefault(); }}
      onPointerDown={event => {
        if (!event.isPrimary || event.button !== 0) return;
        if (!scrolling) {
          drag.current.id = -1;
          drag.current.moved = false;
          return;
        }
        const row = track.current!;
        drag.current = {
          id: event.pointerId, x: event.clientX, time: Number(row.getAnimations()[0]?.currentTime ?? 0),
          step: row.firstElementChild!.clientWidth, moved: false,
        };
      }}
      onPointerMove={event => {
        const start = drag.current;
        if (event.pointerId !== start.id || !event.buttons) return;
        const dx = event.clientX - start.x;
        if (!start.moved && Math.abs(dx) < 5) return;
        if (!start.moved) {
          start.moved = true;
          event.currentTarget.setPointerCapture(start.id);
          onPreview();
        }
        const animation = track.current?.getAnimations()[0];
        const duration = count * stepMs;
        const time = start.time - dx / start.step * stepMs;
        if (animation) animation.currentTime = ((time % duration) + duration) % duration;
      }}
      onPointerUp={() => { drag.current.id = -1; }}
      onPointerCancel={() => { drag.current.id = -1; }}
      onClickCapture={event => {
        if (drag.current.moved && event.detail) event.preventDefault();
      }}
      onPointerLeave={() => onPreview()}
      onBlur={() => onPreview()}>
      <div ref={track} className="provider-track" data-scroll={scrolling}
        style={{ '--providers': count, animationDuration: count * stepMs + 'ms' } as CSSProperties}>
        {Array.from({ length: scrolling ? count + extra : count }, (_, index) => {
          const model = companies[index % count];
          const brand = resolveBrandKey(modelBrand(model, true));
          const name = (!lang.startsWith('zh') && model.provider_name_en) || model.provider_name || model.provider_name_en || model.model_id;
          const query = model.provider_id != null ? 'provider=' + encodeURIComponent(model.provider_id) : 'q=' + encodeURIComponent(name);
          const duplicate = index >= count;
          return (
            <Link key={index + ':' + model.model_id} to={'/home/models?tab=models&' + query}
              style={{ color: brandInk[brand] || 'var(--ui-ink)' }}
              aria-hidden={duplicate || undefined} tabIndex={duplicate ? -1 : 0} draggable={false}
              title={name} aria-label={home.provider + ' · ' + name}
              onPointerEnter={event => { if (event.pointerType !== 'touch' && !event.buttons) onPreview(model); }}
              onFocus={event => {
                // The accessible links live in the first sequence. Reveal them when tabbing.
                const row = track.current!;
                const box = row.parentElement!.getBoundingClientRect();
                const link = event.currentTarget.getBoundingClientRect();
                const animation = row.getAnimations()[0];
                if (animation && (link.left < box.left || link.right > box.right)) {
                  animation.currentTime = index * stepMs;
                }
                onPreview(model);
              }}>
              <CatalogMark provider model={model} size={24}/>
              {count === 1 && <span>{name}</span>}
            </Link>
          );
        })}
      </div>
    </div>
  );
}
