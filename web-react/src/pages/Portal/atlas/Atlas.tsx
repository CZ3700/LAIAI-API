import { useMemo, useState } from 'react';
import { Link } from 'react-router-dom';
import { Pause, Play } from 'lucide-react';
import { useThemeStore } from '../../../store/theme';
import CatalogMark from '../CatalogMark';
import { modelHref, type PortalModelItem } from '../usePortalData';
import { usePortalCraftCopy } from '../portalCraftCopy';
import { createGlobe } from './globe';
import { createRoute } from './swim';
import { useInk } from './useInk';
import { waypoint } from './projection';
import './atlas.css';

interface AtlasProps {
  models: PortalModelItem[];
  preview?: PortalModelItem;
  paused: boolean;
  onPause: () => void;
}

export default function Atlas({ models, preview, paused, onPause }: AtlasProps) {
  const { copy: { home } } = usePortalCraftCopy();
  const dark = useThemeStore(s => s.themeMode === 'dark');
  const [hover, setHover] = useState<PortalModelItem>();
  const points = useMemo(() => models.map((model, index) => ({
    model, ...waypoint(index, models.length),
  })), [models]);
  const ids = useMemo(() => models.map(item => item.model_id).join(' / ') || 'API', [models]);
  const [route] = useState(createRoute);
  const world = useMemo(() => createGlobe(ids, dark, route), [ids, dark, route]);
  const { canvas, refresh } = useInk(world.draw, paused);
  const selectedId = (hover || preview)?.model_id;
  const active = points.find(({ model }) => model.model_id === selectedId);
  const action = paused ? home.play : home.pause;

  return (
    <div className="atlas" data-paused={paused}>
      <canvas ref={canvas} aria-hidden
        onPointerDown={event => {
          event.currentTarget.setPointerCapture(event.pointerId);
          world.begin(event.clientX, event.timeStamp);
        }}
        onPointerMove={event => {
          if (!event.currentTarget.hasPointerCapture(event.pointerId)) return;
          world.move(event.clientX, event.timeStamp);
          refresh.current();
        }}
        onLostPointerCapture={event => world.end(event.timeStamp)}/>
      <svg viewBox="0 0 1000 1000" className="atlas-orbit" aria-hidden fill="none" stroke="currentColor">
        <circle cx="500" cy="500" r="354" opacity=".34"/>
        <ellipse cx="500" cy="500" rx="498" ry="396" transform="rotate(-28 500 500)" opacity=".45"/>
        <g transform="rotate(-28 500 500)">
          <path d="M 1 500 A499 155 0 0 0 999 500" opacity=".52"/>
          <path d="M1 500 A499 155 0 0 1 173 383 M827 383 A499 155 0 0 1 999 500" opacity=".48" strokeDasharray="4 5"/>
          <path className="atlas-comet" visibility={active ? 'hidden' : 'visible'} d="M 1 500 A499 155 0 0 0 999 500" stroke="var(--ui-accent)"
            strokeWidth="4" pathLength="1" strokeLinecap="round" strokeDasharray=".002 .009 .004 .01 .024 1"/>
        </g>
        {active && <Dispatch key={active.model.model_id} left={active.left} top={active.top}/>}
      </svg>
      {points.map(({ model, left, top }, index) => {
        const selected = active?.model === model;
        const name = model.name || model.model_id;
        return (
          <Link key={model.model_id} className="atlas-pin" to={modelHref(model)}
            tabIndex={(active ? selected : index === 0) ? 0 : -1}
            onKeyDown={event => {
              if (event.key !== 'ArrowRight' && event.key !== 'ArrowLeft') return;
              event.preventDefault();
              const link = event.currentTarget;
              const siblings = link.parentElement!.querySelectorAll<HTMLAnchorElement>('.atlas-pin');
              siblings[(index + (event.key === 'ArrowRight' ? 1 : -1) + siblings.length) % siblings.length]?.focus();
            }}
            aria-label={name === model.model_id ? name : name + ' · ' + model.model_id}
            style={{left:left+'%',top:top+'%',width:228/models.length+'%'}}
            data-below={top > 66 && top < 87} data-focus={selected}
            data-side={left < 30 ? 'left' : left > 70 ? 'right' : 'center'}
            onFocus={() => setHover(model)} onBlur={() => setHover(undefined)}
            onPointerEnter={() => setHover(model)} onPointerLeave={() => setHover(undefined)}>
            <i aria-hidden/>
            {selected && <span>
              <CatalogMark model={model} size={17}/><span>{model.model_id}</span>
            </span>}
          </Link>
        );
      })}
      <button type="button" className="atlas-play" title={action} aria-label={action}
        onClick={onPause}>
        {paused ? <Play size={13} fill="currentColor"/> : <Pause size={13} fill="currentColor"/>}
      </button>
    </div>
  );
}

// Only draw the selected route. Its endpoint shares the link's coordinates.
function Dispatch({ left, top }: { left: number; top: number }) {
  const x = left * 10, y = top * 10;
  const cx = (x + 500) / 2 + (y - 500) * .32;
  const cy = (y + 500) / 2 - (x - 500) * .32;
  const path = 'M500 500 Q' + cx + ' ' + cy + ' ' + x + ' ' + y;
  return (
    <g stroke="var(--ui-accent)">
      <circle cx="500" cy="500" r="7" strokeWidth="3" stroke="var(--ui-canvas)" fill="var(--ui-accent)"/>
      <path d={path} strokeWidth="1.6" opacity=".64"/>
      <path className="atlas-comet atlas-dispatch" d={path} strokeWidth="4" pathLength="1"
        strokeLinecap="round" strokeDasharray=".004 .015 .007 .012 .06 .952"/>
    </g>
  );
}
