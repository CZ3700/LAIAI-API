import React, { useEffect, useId, useMemo, useRef, useState } from 'react';
import LaiaiBrandMark from '../../components/LaiaiBrandMark';

function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState<boolean>(() =>
    typeof window !== 'undefined' && window.matchMedia
      ? window.matchMedia('(prefers-reduced-motion: reduce)').matches
      : false,
  );

  useEffect(() => {
    if (typeof window === 'undefined' || !window.matchMedia) return;
    const mq = window.matchMedia('(prefers-reduced-motion: reduce)');
    const sync = () => setReduced(mq.matches);
    sync();
    mq.addEventListener('change', sync);
    return () => mq.removeEventListener('change', sync);
  }, []);

  return reduced;
}

/**
 * Observes [data-reveal] blocks with threshold 0 so tall mobile sections
 * reveal reliably on scroll while respecting prefers-reduced-motion.
 */
export function useEditorialReveal(): void {
  const reducedMotion = usePrefersReducedMotion();

  useEffect(() => {
    const nodes = Array.from(document.querySelectorAll<HTMLElement>('[data-reveal]'));
    if (nodes.length === 0) return;

    if (reducedMotion || typeof IntersectionObserver === 'undefined') {
      nodes.forEach((el) => el.classList.add('is-visible'));
      return;
    }

    const revealVisibleNow = () => {
      const vh = window.innerHeight || 900;
      nodes.forEach((el) => {
        if (el.getBoundingClientRect().top <= vh + 40) {
          el.classList.add('is-visible');
        }
      });
    };

    const rafId = window.requestAnimationFrame(revealVisibleNow);

    const io = new IntersectionObserver(
      (entries) => {
        for (const entry of entries) {
          if (entry.isIntersecting) {
            entry.target.classList.add('is-visible');
            io.unobserve(entry.target);
          }
        }
      },
      { threshold: 0, rootMargin: '60px 0px -12px 0px' },
    );

    nodes.forEach((el) => io.observe(el));

    return () => {
      window.cancelAnimationFrame(rafId);
      io.disconnect();
    };
  }, [reducedMotion]);
}

/**
 * Eased integer count-up triggered when element enters viewport.
 */
export function useCountUp(target: number, active: boolean, durationMs = 760): number {
  const reducedMotion = usePrefersReducedMotion();
  const [val, setVal] = useState<number>(() => (reducedMotion ? target : 0));

  useEffect(() => {
    if (!active) return;
    if (reducedMotion || target <= 0) {
      setVal(target);
      return;
    }

    let rafId = 0;
    const start = performance.now();

    const step = (now: number) => {
      const progress = Math.min(1, (now - start) / durationMs);
      const eased = 1 - Math.pow(1 - progress, 3);
      setVal(Math.round(target * eased));
      if (progress < 1) {
        rafId = window.requestAnimationFrame(step);
      }
    };

    rafId = window.requestAnimationFrame(step);
    return () => {
      if (rafId) window.cancelAnimationFrame(rafId);
    };
  }, [target, active, durationMs, reducedMotion]);

  return val;
}

export interface HalftoneDotCanvasProps {
  className?: string;
  variant?: 'hero' | 'cta';
}

/**
 * Interactive ambient halftone dot-matrix canvas backdrop.
 * Gently undulates in Warm Ink & blooms in Terracotta near pointer hover.
 */
export const HalftoneDotCanvas: React.FC<HalftoneDotCanvasProps> = ({
  className,
  variant = 'hero',
}) => {
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const reducedMotion = usePrefersReducedMotion();

  useEffect(() => {
    const canvas = canvasRef.current;
    const parent = canvas?.parentElement;
    if (!canvas || !parent) return;

    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    let rafId = 0;
    let width = 0;
    let height = 0;
    let dpr = 1;
    let inView = true;
    let isDark =
      document.documentElement.getAttribute('data-theme') === 'dark' ||
      document.documentElement.classList.contains('dark');

    const pointer = { x: -9999, y: -9999, tx: -9999, ty: -9999, active: false };

    const updateSize = () => {
      const rect = parent.getBoundingClientRect();
      width = Math.max(1, Math.floor(rect.width));
      height = Math.max(1, Math.floor(rect.height));
      dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.floor(width * dpr);
      canvas.height = Math.floor(height * dpr);
      canvas.style.width = `${width}px`;
      canvas.style.height = `${height}px`;
    };

    const drawFrame = (timeMs: number) => {
      const t = timeMs * 0.001;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, width, height);

      if (pointer.active) {
        pointer.x += (pointer.tx - pointer.x) * 0.16;
        pointer.y += (pointer.ty - pointer.y) * 0.16;
      }

      const spacing = variant === 'hero' ? 18 : 16;
      const cols = Math.ceil(width / spacing) + 1;
      const rows = Math.ceil(height / spacing) + 1;
      const centerX = width * (variant === 'hero' ? 0.68 : 0.8);
      const centerY = height * 0.48;
      const maxDist = Math.max(width, height) * 0.62;

      const baseRgb = isDark ? '249, 248, 244' : '20, 20, 19';
      const accentRgb = isDark ? '220, 122, 84' : '201, 100, 66';

      for (let r = 0; r < rows; r++) {
        const y = r * spacing + spacing * 0.5;
        for (let c = 0; c < cols; c++) {
          const x = c * spacing + spacing * 0.5;
          const dx = x - centerX;
          const dy = y - centerY;
          const radial = Math.max(0, 1 - Math.hypot(dx, dy) / maxDist);
          if (radial <= 0.03) continue;

          const wave = reducedMotion ? 0 : Math.sin(t * 1.15 + c * 0.34 + r * 0.26) * 0.22;
          let pointerBoost = 0;
          if (!reducedMotion && pointer.active) {
            const pDist = Math.hypot(x - pointer.x, y - pointer.y);
            if (pDist < 170) {
              pointerBoost = Math.pow(1 - pDist / 170, 1.8);
            }
          }

          const radius =
            (variant === 'hero' ? 1.25 : 1.05) + radial * 0.45 + pointerBoost * 1.65;
          const alpha = Math.min(
            0.85,
            radial * radial * (0.28 + wave * 0.12) + pointerBoost * 0.58,
          );

          if (alpha <= 0.015) continue;

          ctx.fillStyle =
            pointerBoost > 0.14
              ? `rgba(${accentRgb}, ${alpha.toFixed(3)})`
              : `rgba(${baseRgb}, ${alpha.toFixed(3)})`;
          ctx.beginPath();
          ctx.arc(x, y, radius, 0, Math.PI * 2);
          ctx.fill();
        }
      }
    };

    const tick = (now: number) => {
      if (!inView || document.hidden || reducedMotion) {
        rafId = 0;
        return;
      }
      drawFrame(now);
      rafId = window.requestAnimationFrame(tick);
    };

    const startLoop = () => {
      if (reducedMotion) {
        drawFrame(0);
        return;
      }
      if (!rafId && inView && !document.hidden) {
        rafId = window.requestAnimationFrame(tick);
      }
    };

    const stopLoop = () => {
      if (rafId) {
        window.cancelAnimationFrame(rafId);
        rafId = 0;
      }
    };

    updateSize();
    drawFrame(0);

    const ro =
      typeof ResizeObserver !== 'undefined'
        ? new ResizeObserver(() => {
            updateSize();
            if (reducedMotion) drawFrame(0);
          })
        : null;
    ro?.observe(parent);

    const io =
      typeof IntersectionObserver !== 'undefined'
        ? new IntersectionObserver(
            (entries) => {
              inView = entries.some((entry) => entry.isIntersecting);
              if (inView) startLoop();
              else stopLoop();
            },
            { threshold: 0.01 },
          )
        : null;
    io?.observe(parent);

    const mo = new MutationObserver(() => {
      isDark =
        document.documentElement.getAttribute('data-theme') === 'dark' ||
        document.documentElement.classList.contains('dark');
      if (reducedMotion) drawFrame(0);
    });
    mo.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme', 'class'],
    });

    const onPointerMove = (e: PointerEvent) => {
      const rect = parent.getBoundingClientRect();
      pointer.tx = e.clientX - rect.left;
      pointer.ty = e.clientY - rect.top;
      if (!pointer.active) {
        pointer.x = pointer.tx;
        pointer.y = pointer.ty;
        pointer.active = true;
      }
    };
    const onPointerLeave = () => {
      pointer.active = false;
    };
    const onVisibility = () => {
      if (document.hidden) stopLoop();
      else startLoop();
    };

    if (!reducedMotion) {
      parent.addEventListener('pointermove', onPointerMove, { passive: true });
      parent.addEventListener('pointerleave', onPointerLeave);
      document.addEventListener('visibilitychange', onVisibility);
      startLoop();
    }

    return () => {
      stopLoop();
      ro?.disconnect();
      io?.disconnect();
      mo.disconnect();
      parent.removeEventListener('pointermove', onPointerMove);
      parent.removeEventListener('pointerleave', onPointerLeave);
      document.removeEventListener('visibilitychange', onVisibility);
    };
  }, [variant, reducedMotion]);

  return <canvas ref={canvasRef} className={className} aria-hidden="true" />;
};

export interface HalftonePrismArtProps {
  className?: string;
  compact?: boolean;
  interactive?: boolean;
}

interface PyramidDot {
  cx: number;
  cy: number;
  r: number;
  fill: string;
  opacity: number;
  delay: number;
}

/**
 * Dual-mode mockup-faithful LAIAI 3D gateway visual:
 * - Light mode: isometric architectural Warm Paper & Terracotta gateway cluster with conduit pulses
 * - Dark mode: isometric wire plane + luminous terracotta 3D dot-matrix pyramid
 */
export const HalftonePrismArt: React.FC<HalftonePrismArtProps> = ({
  className,
  compact = false,
  interactive = false,
}) => {
  const uid = useId().replace(/:/g, '');
  const reducedMotion = usePrefersReducedMotion();
  const stageRef = useRef<HTMLDivElement>(null);

  const stippleDarkId = `prism-stipple-dark-${uid}`;
  const stippleWarmId = `prism-stipple-warm-${uid}`;
  const darkGlowId = `prism-dark-glow-${uid}`;
  const conduitLeftId = `prism-conduit-l-${uid}`;
  const conduitRightId = `prism-conduit-r-${uid}`;
  const conduitTopId = `prism-conduit-t-${uid}`;
  const conduitBottomId = `prism-conduit-b-${uid}`;

  // Precompute deterministic 3D isometric dot-matrix pyramid coordinates for Dark Mode
  const darkPyramidDots = useMemo<PyramidDot[]>(() => {
    const dots: PyramidDot[] = [];
    const apex = { x: 220, y: 54 };
    const leftBase = { x: 108, y: 266 };
    const centerBase = { x: 220, y: 316 };
    const rightBase = { x: 332, y: 266 };
    const rows = 18;

    for (let r = 0; r <= rows; r++) {
      const tRow = r / rows;
      const steps = Math.max(1, r);

      // Left illuminated terracotta facet
      for (let s = 0; s <= steps; s++) {
        const ts = steps === 0 ? 0.5 : s / steps;
        const bx = leftBase.x + (centerBase.x - leftBase.x) * ts;
        const by = leftBase.y + (centerBase.y - leftBase.y) * ts;
        const cx = apex.x + (bx - apex.x) * tRow;
        const cy = apex.y + (by - apex.y) * tRow;
        const edgeFactor = ts * 0.45 + (1 - tRow) * 0.55;
        dots.push({
          cx: Number(cx.toFixed(1)),
          cy: Number(cy.toFixed(1)),
          r: 1.55 + edgeFactor * 1.15,
          fill: edgeFactor > 0.62 ? '#F1B397' : '#DC7A54',
          opacity: 0.42 + edgeFactor * 0.54,
          delay: Number(((r * 0.08 + s * 0.04) % 2.4).toFixed(2)),
        });
      }

      // Right shaded amber/terracotta facet (skip shared ridge s = 0 to prevent overlap)
      for (let s = 1; s <= steps; s++) {
        const ts = s / steps;
        const bx = centerBase.x + (rightBase.x - centerBase.x) * ts;
        const by = centerBase.y + (rightBase.y - centerBase.y) * ts;
        const cx = apex.x + (bx - apex.x) * tRow;
        const cy = apex.y + (by - apex.y) * tRow;
        const fade = (1 - ts * 0.55) * (0.45 + (1 - tRow) * 0.4);
        dots.push({
          cx: Number(cx.toFixed(1)),
          cy: Number(cy.toFixed(1)),
          r: 1.35 + fade * 0.9,
          fill: '#C96442',
          opacity: Math.max(0.22, fade * 0.85),
          delay: Number(((r * 0.08 + s * 0.05) % 2.4).toFixed(2)),
        });
      }
    }
    return dots;
  }, []);

  // Gentle 3D pointer tilt on desktop Hero
  useEffect(() => {
    if (!interactive || reducedMotion) return;
    const stage = stageRef.current;
    if (!stage) return;
    if (typeof window !== 'undefined' && window.matchMedia('(pointer: coarse)').matches) return;

    let rafId = 0;
    let curRx = 0;
    let curRy = 0;
    let targetRx = 0;
    let targetRy = 0;
    let hovered = false;

    const animate = () => {
      curRx += (targetRx - curRx) * 0.12;
      curRy += (targetRy - curRy) * 0.12;
      stage.style.transform = `perspective(960px) rotateX(${curRx.toFixed(2)}deg) rotateY(${curRy.toFixed(2)}deg)`;

      if (hovered || Math.abs(targetRx - curRx) > 0.02 || Math.abs(targetRy - curRy) > 0.02) {
        rafId = window.requestAnimationFrame(animate);
      } else {
        stage.style.transform = '';
        rafId = 0;
      }
    };

    const onMove = (e: PointerEvent) => {
      const rect = stage.getBoundingClientRect();
      const nx = (e.clientX - rect.left) / Math.max(1, rect.width) - 0.5;
      const ny = (e.clientY - rect.top) / Math.max(1, rect.height) - 0.5;
      targetRy = nx * 8;
      targetRx = -ny * 7;
      hovered = true;
      if (!rafId) rafId = window.requestAnimationFrame(animate);
    };

    const onLeave = () => {
      hovered = false;
      targetRx = 0;
      targetRy = 0;
      if (!rafId) rafId = window.requestAnimationFrame(animate);
    };

    stage.addEventListener('pointermove', onMove, { passive: true });
    stage.addEventListener('pointerleave', onLeave);

    return () => {
      if (rafId) window.cancelAnimationFrame(rafId);
      stage.style.transform = '';
      stage.removeEventListener('pointermove', onMove);
      stage.removeEventListener('pointerleave', onLeave);
    };
  }, [interactive, reducedMotion]);

  return (
    <div
      ref={stageRef}
      className={`ed-prism-stage ${!compact && !reducedMotion ? 'ed-prism-float' : ''} ${className || ''}`}
      style={{ maxWidth: compact ? 220 : 460, width: '100%' }}
    >
      {/* LIGHT MODE: Isometric Architectural Warm Paper & Terracotta Cluster */}
      <svg
        className="ed-prism-layer ed-prism-light"
        viewBox="0 0 460 390"
        width="460"
        height="390"
        role="img"
        aria-label="LAIAI Isometric Multimodal Gateway Architecture"
      >
        <defs>
          <pattern id={stippleDarkId} width="6" height="6" patternUnits="userSpaceOnUse">
            <circle cx="3" cy="3" r="1.05" fill="#2D2926" opacity="0.22" />
          </pattern>
          <pattern id={stippleWarmId} width="6" height="6" patternUnits="userSpaceOnUse">
            <circle cx="3" cy="3" r="1.25" fill="#C96442" opacity="0.52" />
          </pattern>
        </defs>

        {/* Isometric Base Slab / Platform */}
        <g stroke="#2D2926" strokeWidth="1.25" strokeLinejoin="round">
          {/* Bottom platform rim */}
          <polygon points="48,224 230,334 412,224 412,236 230,346 48,236" fill="#C96442" fillOpacity="0.88" />
          <polygon points="48,224 230,118 412,224 230,334" fill="#FDFCF9" />
          <polygon points="48,224 230,118 412,224 230,334" fill={`url(#${stippleDarkId})`} opacity="0.5" />

          {/* Back tall column stack */}
          <polygon points="222,38 264,62 222,86 180,62" fill="#FDFCF9" />
          <polygon points="180,62 222,86 222,160 180,136" fill="#F0EDE6" />
          <polygon points="222,86 264,62 264,136 222,160" fill="#E39778" />
          <polygon points="222,86 264,62 264,136 222,160" fill={`url(#${stippleWarmId})`} />

          {/* Upper-left chamfered compute cube */}
          <polygon points="122,94 166,120 122,146 78,120" fill="#FAF9F5" />
          <polygon points="78,120 122,146 122,202 78,176" fill="#E7C2B1" />
          <polygon points="78,120 122,146 122,202 78,176" fill={`url(#${stippleWarmId})`} />
          <polygon points="122,146 166,120 166,176 122,202" fill="#C96442" fillOpacity="0.84" />

          {/* Upper-right stacked node */}
          <polygon points="336,104 374,126 336,148 298,126" fill="#FAF9F5" />
          <polygon points="298,126 336,148 336,204 298,182" fill="#F0EDE6" />
          <polygon points="336,148 374,126 374,182 336,204" fill="#D98364" />
          <polygon points="336,148 374,126 374,182 336,204" fill={`url(#${stippleDarkId})`} />

          {/* Lower-left stepped plinth */}
          <polygon points="94,202 138,228 94,254 50,228" fill="#FAF9F5" />
          <polygon points="50,228 94,254 94,296 50,270" fill="#C96442" fillOpacity="0.85" />
          <polygon points="94,254 138,228 138,270 94,296" fill="#8C4128" />
          <polygon points="94,254 138,228 138,270 94,296" fill={`url(#${stippleDarkId})`} />

          {/* Lower-right plinth */}
          <polygon points="348,200 390,224 348,248 306,224" fill="#FDFCF9" />
          <polygon points="306,224 348,248 348,292 306,268" fill="#F0EDE6" />
          <polygon points="348,248 390,224 390,268 348,292" fill="#D57B5A" />

          {/* Central Routing Core Cube */}
          <polygon points="230,136 286,168 230,200 174,168" fill="#FDFCF9" />
          <polygon points="174,168 230,200 230,272 174,240" fill="#F0EDE6" />
          <polygon points="174,168 230,200 230,272 174,240" fill={`url(#${stippleDarkId})`} />
          <polygon points="230,200 286,168 286,240 230,272" fill="#E39A7C" />
          <polygon points="230,200 286,168 286,240 230,272" fill={`url(#${stippleWarmId})`} />

          {/* Top Inverted Terracotta Funnel above Core */}
          <polygon points="200,88 260,88 230,138" fill="#FAF9F5" />
          <polygon points="230,88 260,88 230,138" fill="#C96442" fillOpacity="0.88" />
          <ellipse cx="230" cy="88" rx="30" ry="11" fill="#FDFCF9" stroke="#2D2926" />

          {/* Recessed Core Diamond Socket */}
          <circle cx="202" cy="218" r="16" fill="#2D2926" />
          <circle cx="202" cy="218" r="8" fill="#C96442" />

          {/* Bottom foreground anchor cube */}
          <polygon points="230,282 266,302 230,322 194,302" fill="#FAF9F5" />
          <polygon points="194,302 230,322 230,362 194,342" fill="#C96442" />
          <polygon points="230,322 266,302 266,342 230,362" fill="#8C4128" />
        </g>

        {/* Four Isometric Signal Conduits */}
        <g fill="none" stroke="#2D2926" strokeWidth="5.5" strokeLinecap="round" strokeLinejoin="round">
          <path d="M 122 172 L 154 190 L 182 206" strokeOpacity="0.9" />
          <path d="M 336 168 L 304 186 L 274 204" strokeOpacity="0.9" />
          <path d="M 94 252 L 144 224 L 184 224" strokeOpacity="0.9" />
          <path d="M 262 238 L 306 264 L 348 242" strokeOpacity="0.9" />
        </g>
        <g fill="none" stroke="#F0EDE6" strokeWidth="3" strokeLinecap="round" strokeLinejoin="round">
          <path id={conduitLeftId} d="M 122 172 L 154 190 L 182 206" />
          <path id={conduitRightId} d="M 336 168 L 304 186 L 274 204" />
          <path id={conduitTopId} d="M 94 252 L 144 224 L 184 224" />
          <path id={conduitBottomId} d="M 348 242 L 306 264 L 262 238" />
        </g>

        {/* Flowing Terracotta Signal Pulses along Conduits */}
        {!reducedMotion && (
          <g>
            {[
              { id: conduitLeftId, dur: '2.4s', begin: '0s' },
              { id: conduitRightId, dur: '2.6s', begin: '0.6s' },
              { id: conduitTopId, dur: '2.2s', begin: '1.1s' },
              { id: conduitBottomId, dur: '2.8s', begin: '1.5s' },
            ].map((pulse) => (
              <circle key={pulse.id} r="3.4" fill="#C96442">
                <animateMotion dur={pulse.dur} begin={pulse.begin} repeatCount="indefinite">
                  <mpath href={`#${pulse.id}`} />
                </animateMotion>
              </circle>
            ))}
          </g>
        )}
      </svg>

      {/* DARK MODE: Isometric Wire Grid Plane + Luminous 3D Dot-Matrix Pyramid */}
      <svg
        className="ed-prism-layer ed-prism-dark"
        viewBox="0 0 440 380"
        width="440"
        height="380"
        role="img"
        aria-label="LAIAI Luminous Halftone Dot-Matrix Prism"
      >
        <defs>
          <radialGradient id={darkGlowId} cx="50%" cy="54%" r="48%">
            <stop offset="0%" stopColor="#DC7A54" stopOpacity="0.34" />
            <stop offset="52%" stopColor="#DC7A54" stopOpacity="0.1" />
            <stop offset="100%" stopColor="#DC7A54" stopOpacity="0" />
          </radialGradient>
        </defs>

        <circle cx="220" cy="212" r="172" fill={`url(#${darkGlowId})`} />

        {/* Isometric Perspective Grid Plane */}
        <g stroke="rgba(220, 122, 84, 0.22)" strokeWidth="1" fill="none">
          {[-2, -1, 0, 1, 2].map((step) => {
            const ox = step * 34;
            const oy = step * 19;
            return (
              <g key={step}>
                <line x1={76 + ox} y1={288 - oy} x2={212 + ox} y2={210 - oy} />
                <line x1={144 + ox} y1={226 + oy} x2={296 + ox} y2={314 + oy} />
              </g>
            );
          })}
          <polygon
            points="220,206 376,294 220,356 64,294"
            stroke="rgba(249, 248, 244, 0.14)"
            strokeWidth="1"
          />
        </g>

        {/* Pyramid Wire Silhouette */}
        <g stroke="rgba(241, 179, 151, 0.34)" strokeWidth="1" fill="none">
          <polyline points="108,266 220,54 332,266" />
          <line x1="220" y1="54" x2="220" y2="316" />
          <polyline points="108,266 220,316 332,266" />
        </g>

        {/* 3D Halftone Dot-Matrix Terracotta Lattice */}
        <g>
          {darkPyramidDots.map((dot, idx) => (
            <circle
              key={idx}
              cx={dot.cx}
              cy={dot.cy}
              r={dot.r}
              fill={dot.fill}
              opacity={dot.opacity}
              className={!reducedMotion ? 'ed-dark-dot-pulse' : undefined}
              style={!reducedMotion ? { animationDelay: `${dot.delay}s` } : undefined}
            />
          ))}
        </g>
      </svg>
    </div>
  );
};

export interface RoutingChannelItem {
  id: string;
  label: string;
  region: string;
  latency: string;
  role: string;
}

export interface BezierRoutingDiagramProps {
  entries: readonly string[];
  channels: readonly RoutingChannelItem[];
  hubLabel: string;
  activeNotePrefix: string;
}

const LEFT_Y_POINTS = [33.5, 100.5, 167.5, 234.5] as const;
const RIGHT_Y_POINTS = [44.67, 134, 223.33] as const;
const HUB_Y = 134;

/**
 * Interactive 3-stage Bezier node routing topology for Home Section 02.
 * Includes animated terracotta data packets flowing through the active channel
 * plus gentle auto-cycling until the user clicks a channel manually.
 */
export const BezierRoutingDiagram: React.FC<BezierRoutingDiagramProps> = ({
  entries,
  channels,
  hubLabel,
  activeNotePrefix,
}) => {
  const uid = useId().replace(/:/g, '');
  const reducedMotion = usePrefersReducedMotion();
  const cardRef = useRef<HTMLDivElement>(null);

  const [activeId, setActiveId] = useState<string>(channels[0]?.id || 'sg');
  const [userLocked, setUserLocked] = useState(false);
  const [inView, setInView] = useState(false);

  const activeChannel = channels.find((item) => item.id === activeId) || channels[0];

  useEffect(() => {
    const el = cardRef.current;
    if (!el || typeof IntersectionObserver === 'undefined') return;
    const io = new IntersectionObserver(
      (entryList) => setInView(entryList.some((item) => item.isIntersecting)),
      { threshold: 0.25 },
    );
    io.observe(el);
    return () => io.disconnect();
  }, []);

  useEffect(() => {
    if (reducedMotion || userLocked || !inView || channels.length < 2) return;
    const timer = window.setInterval(() => {
      setActiveId((prev) => {
        const curIdx = channels.findIndex((c) => c.id === prev);
        const nextIdx = (curIdx + 1) % channels.length;
        return channels[nextIdx]?.id || prev;
      });
    }, 4500);
    return () => window.clearInterval(timer);
  }, [reducedMotion, userLocked, inView, channels]);

  return (
    <div ref={cardRef} className="ed-route-card">
      <div className="ed-route-stage">
        {/* Stage 1: Protocol Entries */}
        <div className="ed-route-col ed-route-entries" aria-label="Protocol entries">
          {entries.slice(0, 4).map((entry) => (
            <div key={entry} className="ed-route-node">
              <span className="ed-route-dot" aria-hidden="true" />
              <span className="ed-route-label">{entry}</span>
            </div>
          ))}
        </div>

        {/* Connector A: Entries -> Gateway Hub */}
        <svg
          className="ed-route-svg"
          viewBox="0 0 48 268"
          preserveAspectRatio="none"
          aria-hidden="true"
        >
          {LEFT_Y_POINTS.map((y, idx) => {
            const pathId = `ed-in-${uid}-${idx}`;
            const d = `M 0 ${y} C 22 ${y}, 26 ${HUB_Y}, 48 ${HUB_Y}`;
            return (
              <g key={idx}>
                <path
                  id={pathId}
                  d={d}
                  className="ed-route-path ed-route-path-flow"
                  vectorEffect="non-scaling-stroke"
                />
                {!reducedMotion && (
                  <circle r="3" fill="var(--ed-accent)" opacity="0.88">
                    <animateMotion
                      dur={`${2.1 + idx * 0.25}s`}
                      begin={`${idx * 0.45}s`}
                      repeatCount="indefinite"
                    >
                      <mpath href={`#${pathId}`} />
                    </animateMotion>
                  </circle>
                )}
              </g>
            );
          })}
        </svg>

        {/* Stage 2: Central LAIAI Gateway Hub */}
        <div className="ed-route-hub-wrap">
          <div className="ed-route-hub">
            <LaiaiBrandMark size={24} />
            <span className="ed-route-hub-title">LAIAI</span>
            <span className="ed-route-hub-sub">{hubLabel}</span>
          </div>
        </div>

        {/* Connector B: Gateway Hub -> Interactive Channel Pools */}
        <svg
          className="ed-route-svg"
          viewBox="0 0 48 268"
          preserveAspectRatio="none"
          aria-hidden="true"
        >
          {channels.slice(0, 3).map((channel, idx) => {
            const targetY = RIGHT_Y_POINTS[idx] ?? HUB_Y;
            const isActive = channel.id === activeChannel?.id;
            const pathId = `ed-out-${uid}-${channel.id}`;
            const d = `M 0 ${HUB_Y} C 22 ${HUB_Y}, 26 ${targetY}, 48 ${targetY}`;
            return (
              <g key={channel.id}>
                <path
                  id={pathId}
                  d={d}
                  className={`ed-route-path ${isActive ? 'is-active ed-route-path-flow' : ''}`}
                  vectorEffect="non-scaling-stroke"
                />
                {isActive && !reducedMotion && (
                  <circle key={`pkt-${channel.id}`} r="3.4" fill="var(--ed-accent)">
                    <animateMotion dur="1.8s" repeatCount="indefinite">
                      <mpath href={`#${pathId}`} />
                    </animateMotion>
                  </circle>
                )}
              </g>
            );
          })}
        </svg>

        {/* Stage 3: Clickable Channel Nodes */}
        <div className="ed-route-col ed-route-channels" role="group" aria-label="Upstream channel pools">
          {channels.slice(0, 3).map((channel) => {
            const isActive = channel.id === activeChannel?.id;
            return (
              <button
                key={channel.id}
                type="button"
                onClick={() => {
                  setUserLocked(true);
                  setActiveId(channel.id);
                }}
                aria-pressed={isActive}
                className={`ed-channel-pill ${isActive ? 'is-active' : ''}`}
              >
                <div className="ed-channel-top">
                  <span className="ed-channel-name">{channel.label}</span>
                  <span className="ed-channel-latency">{channel.latency}</span>
                </div>
                <div className="ed-channel-meta">
                  <span>{channel.region}</span>
                  <span>{channel.role}</span>
                </div>
              </button>
            );
          })}
        </div>
      </div>

      {activeChannel && (
        <div className="ed-route-status">
          <span className="ed-status-dot" aria-hidden="true" />
          <span className="ed-route-status-text">
            {activeNotePrefix}
            <strong>{activeChannel.label}</strong>
            <span className="ed-sep">·</span>
            <span>{activeChannel.region}</span>
            <span className="ed-sep">·</span>
            <span className="ed-mono-num">{activeChannel.latency}</span>
          </span>
        </div>
      )}
    </div>
  );
};
