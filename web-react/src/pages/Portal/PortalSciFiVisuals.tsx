import React, { useEffect, useRef, useState } from 'react';
import { useThemeStore } from '../../store/theme';

/**
 * Interactive constellation / starfield canvas.
 * Set `forceCosmos` on intrinsically dark sci-fi bands so stars stay luminous in all theme modes.
 */
export const PortalStarCanvas: React.FC<{ forceCosmos?: boolean; count?: number }> = ({
  forceCosmos = false,
  count = 72,
}) => {
  const canvasRef = useRef<HTMLCanvasElement | null>(null);
  const { themeMode } = useThemeStore();

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    let animId = 0;
    let width = 0;
    let height = 0;
    const pointer = { x: -9999, y: -9999 };

    interface Particle {
      x: number;
      y: number;
      vx: number;
      vy: number;
      r: number;
      alpha: number;
    }

    const particles: Particle[] = [];

    const syncSize = () => {
      const parent = canvas.parentElement;
      width = parent ? parent.clientWidth : window.innerWidth;
      height = parent ? parent.clientHeight : 780;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      canvas.width = Math.max(1, Math.floor(width * dpr));
      canvas.height = Math.max(1, Math.floor(height * dpr));
      canvas.style.width = `${width}px`;
      canvas.style.height = `${height}px`;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };

    syncSize();
    for (let i = 0; i < count; i++) {
      particles.push({
        x: Math.random() * width,
        y: Math.random() * height,
        vx: (Math.random() - 0.5) * 0.42,
        vy: (Math.random() - 0.5) * 0.42,
        r: Math.random() * 1.8 + 0.55,
        alpha: Math.random() * 0.5 + 0.18,
      });
    }

    const onResize = () => syncSize();
    const onMove = (e: MouseEvent) => {
      const rect = canvas.getBoundingClientRect();
      pointer.x = e.clientX - rect.left;
      pointer.y = e.clientY - rect.top;
    };
    const onLeave = () => {
      pointer.x = -9999;
      pointer.y = -9999;
    };

    window.addEventListener('resize', onResize);
    window.addEventListener('mousemove', onMove, { passive: true });
    window.addEventListener('mouseleave', onLeave);

    const isLight = !forceCosmos && themeMode === 'light';
    const dotRgb = isLight ? '37, 89, 246' : '148, 197, 255';
    const lineRgb = isLight ? '79, 70, 229' : '124, 246, 248';
    const maxDist = 140;

    const frame = () => {
      ctx.clearRect(0, 0, width, height);

      for (let i = 0; i < particles.length; i++) {
        const p = particles[i];
        p.x += p.vx;
        p.y += p.vy;
        if (p.x < 0) p.x = width;
        else if (p.x > width) p.x = 0;
        if (p.y < 0) p.y = height;
        else if (p.y > height) p.y = 0;

        ctx.fillStyle = `rgba(${dotRgb}, ${isLight ? p.alpha * 0.65 : p.alpha})`;
        ctx.beginPath();
        ctx.arc(p.x, p.y, p.r, 0, Math.PI * 2);
        ctx.fill();
      }

      for (let i = 0; i < particles.length; i++) {
        const a = particles[i];
        for (let j = i + 1; j < particles.length; j++) {
          const b = particles[j];
          const dx = a.x - b.x;
          const dy = a.y - b.y;
          const dist = Math.hypot(dx, dy);
          if (dist < maxDist) {
            const strength = (1 - dist / maxDist) * (isLight ? 0.14 : 0.22);
            ctx.beginPath();
            ctx.strokeStyle = `rgba(${lineRgb}, ${strength.toFixed(3)})`;
            ctx.lineWidth = 0.8;
            ctx.moveTo(a.x, a.y);
            ctx.lineTo(b.x, b.y);
            ctx.stroke();
          }
        }
        const pd = Math.hypot(a.x - pointer.x, a.y - pointer.y);
        if (pd < 155) {
          const strength = (1 - pd / 155) * (isLight ? 0.2 : 0.34);
          ctx.beginPath();
          ctx.strokeStyle = `rgba(${lineRgb}, ${strength.toFixed(3)})`;
          ctx.lineWidth = 1;
          ctx.moveTo(a.x, a.y);
          ctx.lineTo(pointer.x, pointer.y);
          ctx.stroke();
        }
      }

      animId = window.requestAnimationFrame(frame);
    };

    animId = window.requestAnimationFrame(frame);

    return () => {
      window.cancelAnimationFrame(animId);
      window.removeEventListener('resize', onResize);
      window.removeEventListener('mousemove', onMove);
      window.removeEventListener('mouseleave', onLeave);
    };
  }, [count, forceCosmos, themeMode]);

  return (
    <canvas
      ref={canvasRef}
      aria-hidden="true"
      style={{
        position: 'absolute',
        inset: 0,
        pointerEvents: 'none',
        zIndex: 0,
      }}
    />
  );
};

/**
 * Widescreen animated luminous striped gas-giant planet + layered Saturn rings + sunlit moon.
 */
export const OrbitalHeroHalo: React.FC<{ isLight?: boolean }> = ({ isLight = false }) => (
  <svg
    aria-hidden="true"
    className="portal-planet-shell"
    viewBox="0 0 1440 820"
    fill="none"
    style={{
      position: 'absolute',
      right: '-2%',
      top: '-4%',
      width: 'min(1380px, 92vw)',
      height: 'auto',
      pointerEvents: 'none',
      zIndex: 0,
      opacity: isLight ? 0.92 : 1,
    }}
  >
    <defs>
      {/* Ambient nebula & atmospheric corona */}
      <radialGradient id="planetAmbientAura" cx="52%" cy="46%" r="52%">
        <stop offset="0%" stopColor="#7cf6f8" stopOpacity="0.45" />
        <stop offset="40%" stopColor="#38bdf8" stopOpacity="0.26" />
        <stop offset="70%" stopColor="#2559f6" stopOpacity="0.16" />
        <stop offset="100%" stopColor="#091226" stopOpacity="0" />
      </radialGradient>

      {/* Sunlit upper-left gas giant sphere fill */}
      <radialGradient id="portalPlanetSphere" cx="30%" cy="28%" r="74%">
        <stop offset="0%" stopColor="#f0f9ff" stopOpacity="0.96" />
        <stop offset="22%" stopColor="#7cf6f8" stopOpacity="0.92" />
        <stop offset="48%" stopColor="#38bdf8" stopOpacity="0.78" />
        <stop offset="72%" stopColor="#2559f6" stopOpacity="0.62" />
        <stop offset="92%" stopColor="#1e1b4b" stopOpacity="0.52" />
        <stop offset="100%" stopColor="#0b1120" stopOpacity="0.35" />
      </radialGradient>

      {/* Night-side crescent shadow overlay for 3D spherical volume */}
      <radialGradient id="planetDepthShade" cx="76%" cy="74%" r="72%">
        <stop offset="0%" stopColor="#060914" stopOpacity="0.82" />
        <stop offset="55%" stopColor="#0c152e" stopOpacity="0.42" />
        <stop offset="100%" stopColor="#7cf6f8" stopOpacity="0" />
      </radialGradient>

      {/* Solar flare horizon corona */}
      <radialGradient id="portalHorizonGlow" cx="50%" cy="50%" r="50%">
        <stop offset="0%" stopColor="#ffffff" stopOpacity="0.72" />
        <stop offset="25%" stopColor="#7cf6f8" stopOpacity="0.52" />
        <stop offset="60%" stopColor="#2559f6" stopOpacity="0.22" />
        <stop offset="100%" stopColor="#091226" stopOpacity="0" />
      </radialGradient>

      {/* Ring gradient */}
      <linearGradient id="portalRingArc" x1="0%" y1="15%" x2="100%" y2="85%">
        <stop offset="0%" stopColor="#e0f2fe" stopOpacity="0.88" />
        <stop offset="35%" stopColor="#7cf6f8" stopOpacity="0.85" />
        <stop offset="70%" stopColor="#3b82f6" stopOpacity="0.62" />
        <stop offset="100%" stopColor="#a78bfa" stopOpacity="0.28" />
      </linearGradient>

      {/* Broad translucent striped ring disk gradient */}
      <linearGradient id="ringBandFill" x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" stopColor="#e0f2fe" stopOpacity="0.24" />
        <stop offset="50%" stopColor="#7cf6f8" stopOpacity="0.16" />
        <stop offset="100%" stopColor="#3b82f6" stopOpacity="0.06" />
      </linearGradient>

      {/* Secondary moon gradient */}
      <radialGradient id="moonSphereGrad" cx="32%" cy="32%" r="68%">
        <stop offset="0%" stopColor="#ffffff" stopOpacity="0.95" />
        <stop offset="45%" stopColor="#bae6fd" stopOpacity="0.65" />
        <stop offset="100%" stopColor="#1e3a8a" stopOpacity="0.28" />
      </radialGradient>

      <clipPath id="planetSphereClip">
        <circle cx="910" cy="390" r="272" />
      </clipPath>

      {/* Clips front ring passing IN FRONT of planet lower hemisphere */}
      <clipPath id="frontRingClip">
        <path d="M 160 495 L 1600 220 L 1600 840 L 160 840 Z" />
      </clipPath>
    </defs>

    {/* Wide cosmic atmosphere glow behind planet */}
    <circle cx="910" cy="390" r="450" fill="url(#planetAmbientAura)" />

    {/* Back half of inclined Saturn ring assembly */}
    <g transform="rotate(-17 910 390)">
      <ellipse cx="910" cy="390" rx="595" ry="158" stroke="rgba(167,139,250,0.34)" strokeWidth="1.2" />
      <ellipse cx="910" cy="390" rx="542" ry="138" stroke="url(#ringBandFill)" strokeWidth="26" />
      <ellipse cx="910" cy="390" rx="486" ry="118" stroke="rgba(124,246,248,0.42)" strokeWidth="2" />
      <ellipse
        cx="910"
        cy="390"
        rx="518"
        ry="128"
        stroke="rgba(224,242,254,0.65)"
        strokeWidth="1.5"
        strokeDasharray="24 18"
        className="portal-ring-flow"
      />
    </g>

    {/* Luminous Striped Planet Sphere */}
    <g clipPath="url(#planetSphereClip)">
      <circle cx="910" cy="390" r="272" fill="url(#portalPlanetSphere)" />

      {/* Rotating / Flowing Latitudinal Cloud & Gas Bands */}
      <g transform="rotate(-17 910 390)">
        <g className="portal-planet-stripes">
          <path d="M 520 198 Q 910 226 1300 198 L 1300 230 Q 910 258 520 230 Z" fill="rgba(240, 249, 255, 0.34)" />
          <path d="M 520 248 Q 910 280 1300 248 L 1300 278 Q 910 310 520 278 Z" fill="rgba(14, 116, 144, 0.36)" />
          <path d="M 520 292 Q 910 326 1300 292 L 1300 330 Q 910 364 520 330 Z" fill="rgba(165, 243, 252, 0.42)" />
          <path d="M 520 344 Q 910 378 1300 344 L 1300 374 Q 910 408 520 374 Z" fill="rgba(30, 58, 138, 0.42)" />
          <path d="M 520 388 Q 910 424 1300 388 L 1300 426 Q 910 462 520 426 Z" fill="rgba(224, 242, 254, 0.38)" />
          <path d="M 520 440 Q 910 474 1300 440 L 1300 474 Q 910 508 520 474 Z" fill="rgba(15, 23, 42, 0.44)" />
          <path d="M 520 492 Q 910 524 1300 492 L 1300 532 Q 910 564 520 532 Z" fill="rgba(96, 165, 250, 0.34)" />
          {/* Luminous atmospheric storm eddy */}
          <ellipse cx="835" cy="364" rx="56" ry="18" fill="rgba(255, 255, 255, 0.35)" />
          <ellipse cx="835" cy="364" rx="34" ry="9" fill="rgba(124, 246, 248, 0.52)" />
          <ellipse cx="1010" cy="436" rx="44" ry="13" fill="rgba(165, 243, 252, 0.28)" />
        </g>
      </g>

      {/* Spherical Depth Shading on lower-right night hemisphere */}
      <circle cx="910" cy="390" r="272" fill="url(#planetDepthShade)" />

      {/* Fresnel atmospheric sunlit rim */}
      <circle cx="910" cy="390" r="271" stroke="rgba(165,243,252,0.72)" strokeWidth="2.2" />
    </g>

    {/* Crisp Front Ring Arc wrapping cleanly IN FRONT of striped planet */}
    <g clipPath="url(#frontRingClip)">
      <g transform="rotate(-17 910 390)">
        <ellipse cx="910" cy="390" rx="542" ry="138" stroke="url(#ringBandFill)" strokeWidth="28" />
        <ellipse cx="910" cy="390" rx="548" ry="140" stroke="url(#portalRingArc)" strokeWidth="2.6" />
        <ellipse cx="910" cy="390" rx="486" ry="118" stroke="rgba(165,243,252,0.78)" strokeWidth="1.8" />
        <ellipse
          cx="910"
          cy="390"
          rx="518"
          ry="128"
          stroke="#ffffff"
          strokeOpacity="0.72"
          strokeWidth="1.6"
          strokeDasharray="18 22"
          className="portal-ring-flow"
        />
      </g>
    </g>

    {/* Pulsing Solar Horizon Light Flare */}
    <ellipse cx="905" cy="642" rx="420" ry="95" fill="url(#portalHorizonGlow)" className="portal-flare-pulse" />

    {/* Illuminated Moon Orbiting Right Edge */}
    <g className="portal-moon-drift">
      <circle cx="1315" cy="212" r="42" fill="url(#moonSphereGrad)" stroke="rgba(165,243,252,0.68)" strokeWidth="1.3" />
      <circle cx="1315" cy="212" r="56" stroke="rgba(124,246,248,0.2)" strokeWidth="1" strokeDasharray="3 5" />
    </g>

    {/* Orbiting Telemetry Nodes & Radiant Velocity Streaks */}
    <circle cx="386" cy="526" r="5" fill="#7cf6f8" />
    <circle cx="386" cy="526" r="12" fill="#7cf6f8" fillOpacity="0.22" className="portal-flare-pulse" />
    <circle cx="1210" cy="216" r="4.2" fill="#ffffff" />
    <rect x="975" y="294" width="112" height="3" rx="1.5" fill="rgba(224,242,254,0.78)" />
    <rect x="1098" y="294" width="32" height="3" rx="1.5" fill="rgba(124,246,248,0.85)" />
    <rect x="915" y="458" width="82" height="2.8" rx="1.4" fill="rgba(124,246,248,0.58)" />
    <rect x="646" y="218" width="64" height="2.4" rx="1.2" fill="rgba(167,139,250,0.58)" />
  </svg>
);

/**
 * Glowing sweeping planetary horizon arc above the Horizon Architecture grid.
 */
export const HorizonCurveSvg: React.FC = () => (
  <svg
    aria-hidden="true"
    viewBox="0 0 1440 160"
    fill="none"
    style={{
      position: 'absolute',
      top: 0,
      left: '50%',
      transform: 'translateX(-50%)',
      width: 'min(1840px, 120vw)',
      height: 'auto',
      pointerEvents: 'none',
      zIndex: 0,
    }}
  >
    <defs>
      <linearGradient id="horizonStrokeGrad" x1="0%" y1="50%" x2="100%" y2="50%">
        <stop offset="0%" stopColor="#2559f6" stopOpacity="0" />
        <stop offset="22%" stopColor="#2559f6" stopOpacity="0.65" />
        <stop offset="50%" stopColor="#7cf6f8" stopOpacity="0.95" />
        <stop offset="78%" stopColor="#2559f6" stopOpacity="0.65" />
        <stop offset="100%" stopColor="#2559f6" stopOpacity="0" />
      </linearGradient>
      <radialGradient id="horizonGlowFill" cx="50%" cy="18%" r="55%">
        <stop offset="0%" stopColor="#7cf6f8" stopOpacity="0.22" />
        <stop offset="45%" stopColor="#2559f6" stopOpacity="0.1" />
        <stop offset="100%" stopColor="#070910" stopOpacity="0" />
      </radialGradient>
    </defs>
    <ellipse cx="720" cy="40" rx="680" ry="110" fill="url(#horizonGlowFill)" />
    <path d="M 40 145 Q 720 -35 1400 145" stroke="url(#horizonStrokeGrad)" strokeWidth="2.4" />
    <path d="M 140 155 Q 720 -15 1300 155" stroke="rgba(124,246,248,0.22)" strokeWidth="1" />
  </svg>
);

/**
 * Dark planetary eclipse ringed by glowing tilted cyan-blue orbital halos (Partners Case section).
 */
export const EclipseOrbitSvg: React.FC = () => (
  <svg
    aria-hidden="true"
    viewBox="0 0 680 680"
    fill="none"
    style={{
      width: 'min(580px, 72vw)',
      height: 'auto',
      pointerEvents: 'none',
    }}
  >
    <defs>
      <radialGradient id="eclipseAuraGlow" cx="50%" cy="50%" r="50%">
        <stop offset="32%" stopColor="#070910" stopOpacity="0" />
        <stop offset="46%" stopColor="#2559f6" stopOpacity="0.52" />
        <stop offset="56%" stopColor="#7cf6f8" stopOpacity="0.48" />
        <stop offset="72%" stopColor="#2559f6" stopOpacity="0.16" />
        <stop offset="100%" stopColor="#070910" stopOpacity="0" />
      </radialGradient>
      <radialGradient id="eclipseCoreBody" cx="38%" cy="32%" r="64%">
        <stop offset="0%" stopColor="#0f172a" />
        <stop offset="68%" stopColor="#06080f" />
        <stop offset="100%" stopColor="#03050a" />
      </radialGradient>
      <linearGradient id="saturnRingGrad" x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" stopColor="#7cf6f8" stopOpacity="0.88" />
        <stop offset="50%" stopColor="#3b82f6" stopOpacity="0.72" />
        <stop offset="100%" stopColor="#7cf6f8" stopOpacity="0.35" />
      </linearGradient>
    </defs>

    {/* Halo aura */}
    <circle cx="340" cy="340" r="295" fill="url(#eclipseAuraGlow)" />

    {/* Back tilted ring arc */}
    <ellipse
      cx="340"
      cy="340"
      rx="268"
      ry="86"
      transform="rotate(-14 340 340)"
      stroke="rgba(124,246,248,0.28)"
      strokeWidth="1.4"
    />

    {/* Dark eclipsed planetary body */}
    <circle
      cx="340"
      cy="340"
      r="164"
      fill="url(#eclipseCoreBody)"
      stroke="rgba(124,246,248,0.45)"
      strokeWidth="1.8"
    />
    <circle cx="340" cy="340" r="172" stroke="rgba(37,89,246,0.38)" strokeWidth="1" strokeDasharray="8 10" />

    {/* Front bright glowing ring crossing planet */}
    <path
      d="M 80 398 C 170 462, 510 402, 598 282"
      stroke="url(#saturnRingGrad)"
      strokeWidth="2.6"
      strokeLinecap="round"
    />
    <path
      d="M 106 410 C 194 468, 494 412, 578 302"
      stroke="rgba(124,246,248,0.34)"
      strokeWidth="1"
      strokeDasharray="6 8"
    />

    <circle cx="598" cy="282" r="4.5" fill="#7cf6f8" />
    <circle cx="136" cy="224" r="3.5" fill="#3b82f6" />
  </svg>
);

/**
 * Glowing cyan wireframe globe for multi-region routing matrix.
 */
export const WireframeGlobeSvg: React.FC = () => (
  <svg
    aria-hidden="true"
    viewBox="0 0 260 260"
    fill="none"
    style={{ width: '100%', maxWidth: 215, height: 'auto', display: 'block', margin: '0 auto' }}
  >
    <defs>
      <radialGradient id="globeAuraV2" cx="50%" cy="50%" r="50%">
        <stop offset="0%" stopColor="#7cf6f8" stopOpacity="0.28" />
        <stop offset="70%" stopColor="#2559f6" stopOpacity="0.12" />
        <stop offset="100%" stopColor="#070910" stopOpacity="0" />
      </radialGradient>
    </defs>
    <circle cx="130" cy="130" r="118" fill="url(#globeAuraV2)" />
    <circle cx="130" cy="130" r="88" stroke="rgba(124,246,248,0.62)" strokeWidth="1.2" />
    <ellipse cx="130" cy="130" rx="88" ry="30" stroke="rgba(124,246,248,0.38)" strokeWidth="1" strokeDasharray="3 4" />
    <ellipse cx="130" cy="130" rx="88" ry="60" stroke="rgba(56,189,248,0.28)" strokeWidth="1" />
    <ellipse cx="130" cy="130" rx="34" ry="88" stroke="rgba(124,246,248,0.44)" strokeWidth="1" />
    <ellipse cx="130" cy="130" rx="64" ry="88" stroke="rgba(56,189,248,0.3)" strokeWidth="1" strokeDasharray="3 3" />
    <line x1="42" y1="130" x2="218" y2="130" stroke="rgba(124,246,248,0.4)" strokeWidth="1" />
    <line x1="130" y1="42" x2="130" y2="218" stroke="rgba(124,246,248,0.4)" strokeWidth="1" />
    <path d="M58 98 Q130 48 202 104" stroke="#7cf6f8" strokeWidth="1.5" strokeLinecap="round" />
    <path d="M72 172 Q130 104 196 156" stroke="#3b82f6" strokeWidth="1.5" strokeLinecap="round" />
    <circle cx="96" cy="96" r="3" fill="#7cf6f8" />
    <circle cx="174" cy="108" r="3" fill="#7cf6f8" />
    <circle cx="130" cy="130" r="3.5" fill="#ffffff" />
    <circle cx="84" cy="166" r="2.8" fill="#60a5fa" />
    <circle cx="184" cy="154" r="2.8" fill="#60a5fa" />
  </svg>
);

/**
 * Dotted Global Edge Map with illuminated routing arcs.
 * Supports `dark` (cosmos bands) and `light` (bento metrics panel) modes.
 */
export const DottedWorldMapSvg: React.FC<{ variant?: 'dark' | 'light' }> = ({
  variant = 'dark',
}) => {
  const dotFill = variant === 'dark' ? 'rgba(148,163,184,0.22)' : 'rgba(148,163,184,0.34)';
  const arcPrimary = variant === 'dark' ? '#7cf6f8' : '#06b6d4';
  const arcSecondary = '#2559f6';

  // Stylised geometric continent dot clusters for crisp infinite scaling
  const clusters: [number, number, number][] = [
    // North America
    [130, 88, 1], [150, 80, 1], [170, 84, 1], [190, 90, 1], [210, 96, 1],
    [140, 108, 1], [160, 106, 1], [180, 110, 1], [202, 116, 1], [168, 128, 1], [188, 134, 1],
    // South America
    [225, 195, 1], [242, 205, 1], [235, 224, 1], [250, 232, 1], [240, 252, 1], [232, 272, 1],
    // Europe
    [418, 82, 1], [438, 78, 1], [456, 86, 1], [432, 102, 1], [452, 104, 1], [472, 98, 1],
    // Africa
    [438, 146, 1], [458, 152, 1], [476, 162, 1], [450, 178, 1], [468, 192, 1], [462, 218, 1],
    // Asia & China / Japan / SEA
    [535, 84, 1], [558, 80, 1], [582, 86, 1], [608, 92, 1], [634, 96, 1], [662, 90, 1],
    [548, 106, 1], [574, 108, 1], [600, 112, 1], [626, 118, 1], [652, 118, 1], [682, 114, 1],
    [592, 134, 1], [616, 136, 1], [642, 140, 1], [668, 138, 1], [704, 130, 1],
    [612, 158, 1], [634, 168, 1], [654, 180, 1], [638, 196, 1],
    // Oceania
    [674, 240, 1], [698, 246, 1], [688, 266, 1], [712, 260, 1],
  ];

  const hubs = [
    { x: 185, y: 112 }, // US West/East
    { x: 446, y: 94 },  // Europe
    { x: 636, y: 126 }, // China
    { x: 642, y: 184 }, // Singapore
    { x: 702, y: 126 }, // Tokyo
  ];

  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 840 320"
      fill="none"
      style={{ width: '100%', height: 'auto', display: 'block', pointerEvents: 'none' }}
    >
      {/* Subtle coordinate lattice */}
      {clusters.map(([cx, cy], idx) => (
        <React.Fragment key={idx}>
          <circle cx={cx} cy={cy} r="3.4" fill={dotFill} />
          <circle cx={cx + 9} cy={cy + 6} r="2.2" fill={dotFill} />
        </React.Fragment>
      ))}

      {/* Glowing Routing Arcs converging at Singapore & Global Nodes */}
      <path d="M 642 184 Q 542 74 446 94" stroke={arcPrimary} strokeWidth="1.6" strokeDasharray="4 4" />
      <path d="M 642 184 Q 410 18 185 112" stroke={arcSecondary} strokeWidth="1.6" />
      <path d="M 642 184 Q 658 148 636 126" stroke={arcPrimary} strokeWidth="1.8" />
      <path d="M 642 184 Q 690 156 702 126" stroke={arcPrimary} strokeWidth="1.5" />
      <path d="M 185 112 Q 318 42 446 94" stroke={arcSecondary} strokeWidth="1.3" strokeOpacity="0.65" />

      {hubs.map((h, i) => (
        <g key={i}>
          <circle cx={h.x} cy={h.y} r="7.5" fill={arcSecondary} fillOpacity="0.18" />
          <circle cx={h.x} cy={h.y} r="3.5" fill={i === 3 ? arcPrimary : arcSecondary} />
        </g>
      ))}
    </svg>
  );
};

/* ───────────────────────────────────────────────────────────────
   Layer-2 Unified Strategy Bento Board Visual Components
   ─────────────────────────────────────────────────────────────── */

export const BudgetDonutVisual: React.FC = () => (
  <svg
    aria-hidden="true"
    viewBox="0 0 200 160"
    fill="none"
    style={{ width: 176, height: 142, display: 'block', margin: '0 auto' }}
  >
    <defs>
      <linearGradient id="donutOuterGrad" x1="0%" y1="0%" x2="100%" y2="100%">
        <stop offset="0%" stopColor="#7cf6f8" />
        <stop offset="55%" stopColor="#2559f6" />
        <stop offset="100%" stopColor="#3b82f6" />
      </linearGradient>
      <linearGradient id="donutInnerGrad" x1="100%" y1="0%" x2="0%" y2="100%">
        <stop offset="0%" stopColor="#06b6d4" />
        <stop offset="100%" stopColor="#2559f6" />
      </linearGradient>
    </defs>
    {/* Outer luminous cyan-to-blue donut ring */}
    <circle cx="100" cy="80" r="60" stroke="#e2e8f0" strokeWidth="14" />
    <circle
      cx="100"
      cy="80"
      r="60"
      stroke="url(#donutOuterGrad)"
      strokeWidth="14"
      strokeDasharray="276 380"
      strokeLinecap="round"
      transform="rotate(-90 100 80)"
    />
    {/* Secondary concentric inner arc */}
    <circle cx="100" cy="80" r="39" stroke="#f1f5f9" strokeWidth="9" />
    <circle
      cx="100"
      cy="80"
      r="39"
      stroke="url(#donutInnerGrad)"
      strokeWidth="9"
      strokeDasharray="172 246"
      strokeLinecap="round"
      transform="rotate(38 100 80)"
    />
    <circle cx="100" cy="80" r="21" fill="#ffffff" stroke="#e2e8f0" strokeWidth="1.2" />
    <text x="100" y="84" textAnchor="middle" fill="#0f172a" fontSize="11" fontWeight="800">
      ¥ / $
    </text>
  </svg>
);

export const MultiPathSignalVisual: React.FC = () => (
  <svg
    aria-hidden="true"
    viewBox="0 0 340 156"
    fill="none"
    style={{ width: '100%', maxWidth: 320, height: 146, display: 'block', margin: '0 auto' }}
  >
    <defs>
      <linearGradient id="routeBusGrad" x1="0%" y1="50%" x2="100%" y2="50%">
        <stop offset="0%" stopColor="#06b6d4" />
        <stop offset="50%" stopColor="#2559f6" />
        <stop offset="100%" stopColor="#06b6d4" />
      </linearGradient>
    </defs>

    {/* Flowing multi-protocol curves */}
    <path d="M 24 78 H 66 C 90 78, 96 32, 120 32 H 222 C 246 32, 252 78, 276 78 H 316" stroke="url(#routeBusGrad)" strokeWidth="2.2" />
    <path d="M 66 78 H 276" stroke="#93c5fd" strokeWidth="1.8" />
    <path d="M 66 78 C 90 78, 96 124, 120 124 H 222 C 246 124, 252 78, 276 78" stroke="#67e8f9" strokeWidth="2" />

    {/* Ingress & egress signal nodes */}
    <circle cx="24" cy="78" r="9.5" fill="#eff6ff" stroke="#2559f6" strokeWidth="2" />
    <circle cx="24" cy="78" r="3.8" fill="#2559f6" />

    {/* Light un-heavy route labels */}
    <rect x="92" y="18" width="70" height="28" rx="14" fill="#ffffff" stroke="#cbd5e1" strokeWidth="1.2" />
    <text x="127" y="36" textAnchor="middle" fill="#0f172a" fontSize="11" fontWeight="700">
      OpenAI
    </text>

    <rect x="176" y="18" width="70" height="28" rx="14" fill="#eff6ff" stroke="#93c5fd" strokeWidth="1.2" />
    <text x="211" y="36" textAnchor="middle" fill="#1d4ed8" fontSize="11" fontWeight="700">
      Claude
    </text>

    <rect x="126" y="64" width="88" height="28" rx="14" fill="#2559f6" />
    <text x="170" y="82" textAnchor="middle" fill="#ffffff" fontSize="11" fontWeight="700">
      Gemini
    </text>

    <rect x="122" y="110" width="96" height="28" rx="14" fill="#ecfeff" stroke="#67e8f9" strokeWidth="1.2" />
    <text x="170" y="128" textAnchor="middle" fill="#0e7490" fontSize="11" fontWeight="700">
      Seedance
    </text>

    <circle cx="316" cy="78" r="9.5" fill="#ecfeff" stroke="#06b6d4" strokeWidth="2" />
    <circle cx="316" cy="78" r="3.8" fill="#06b6d4" />
  </svg>
);

export const FailoverShieldVisual: React.FC = () => (
  <svg
    aria-hidden="true"
    viewBox="0 0 180 148"
    fill="none"
    style={{ width: 156, height: 132, display: 'block', margin: '0 auto' }}
  >
    <defs>
      <radialGradient id="shieldGlow" cx="50%" cy="50%" r="50%">
        <stop offset="0%" stopColor="#38bdf8" stopOpacity="0.28" />
        <stop offset="65%" stopColor="#2559f6" stopOpacity="0.1" />
        <stop offset="100%" stopColor="#ffffff" stopOpacity="0" />
      </radialGradient>
      <linearGradient id="shieldBodyGrad" x1="25%" y1="15%" x2="80%" y2="95%">
        <stop offset="0%" stopColor="#7cf6f8" />
        <stop offset="55%" stopColor="#3b82f6" />
        <stop offset="100%" stopColor="#1d4ed8" />
      </linearGradient>
    </defs>
    <circle cx="90" cy="74" r="66" fill="url(#shieldGlow)" />
    <path
      d="M90 16 L136 35 V70 C136 101 116 122 90 132 C64 122 44 101 44 70 V35 L90 16 Z"
      fill="#eff6ff"
      stroke="#bae6fd"
      strokeWidth="2.4"
    />
    <path
      d="M90 26 L126 41 V70 C126 95 110 113 90 121 C70 113 54 95 54 70 V41 L90 26 Z"
      fill="url(#shieldBodyGrad)"
    />
    <path d="M76 74 L86 84 L106 62" stroke="#ffffff" strokeWidth="3.4" strokeLinecap="round" strokeLinejoin="round" />
  </svg>
);

export interface KeymapSpec {
  id: string;
  label: string;
  sub: string;
  badge: string;
  detailZh: string;
  detailEn: string;
}

const KEYMAP_KEYS: KeymapSpec[] = [
  {
    id: 'openai',
    label: 'OpenAI',
    sub: '/v1/chat',
    badge: 'Protocol',
    detailZh: '兼容 Chat Completions / Responses API，标准 SDK 零修改直连。',
    detailEn: 'Native Chat Completions & Responses API compatibility.',
  },
  {
    id: 'claude',
    label: 'Claude',
    sub: '/v1/messages',
    badge: 'Protocol',
    detailZh: '原生透传 Prompt Caching 与 Thinking 扩展块，保留完整推理签名。',
    detailEn: 'Native /v1/messages passthrough with Prompt Caching.',
  },
  {
    id: 'gemini',
    label: 'Gemini',
    sub: '/v1beta',
    badge: 'Protocol',
    detailZh: '支持 Google GenAI 原生百万上下文与多模态流式 SSE 响应。',
    detailEn: 'Google Gemini native generateContent & multimodal streams.',
  },
  {
    id: 'seedance',
    label: 'Seedance',
    sub: 'Ark Video',
    badge: 'Async',
    detailZh: '火山方舟异步视频生成队列调度，按分辨率/时长精准扣费且失败全额回滚。',
    detailEn: 'Volcengine Ark async video tasks with atomic pre-hold refunds.',
  },
  {
    id: 'group',
    label: 'Group ×',
    sub: 'Isolation',
    badge: 'Routing',
    detailZh: '按服务分组隔离通道池、权重优先级与费率系数，业务链路互不干扰。',
    detailEn: 'Isolate upstream channels & ratios cleanly per routing group.',
  },
  {
    id: 'byok',
    label: 'BYOK',
    sub: 'Enterprise',
    badge: 'Security',
    detailZh: '企业支持托管自有上游密钥与 IP 白名单限制，严格守护数据边界。',
    detailEn: 'Bring-Your-Own-Key workspaces with strict IP allowlist guardrails.',
  },
];

export const InteractiveProtocolKeymap: React.FC<{ isEn: boolean }> = ({ isEn }) => {
  const [selectedId, setSelectedId] = useState<string>('group');
  const activeKey = KEYMAP_KEYS.find((k) => k.id === selectedId) || KEYMAP_KEYS[0];

  return (
    <div style={{ width: '100%', maxWidth: 340, margin: '0 auto' }}>
      {/* Flat borderless protocol selectors floating directly on white canvas */}
      <div
        style={{
          display: 'grid',
          gridTemplateColumns: 'repeat(3, minmax(0, 1fr))',
          gap: 7,
        }}
      >
        {KEYMAP_KEYS.map((item) => {
          const active = item.id === selectedId;
          return (
            <button
              key={item.id}
              type="button"
              onClick={() => setSelectedId(item.id)}
              style={{
                textAlign: 'center',
                padding: '9px 6px',
                borderRadius: 999,
                cursor: 'pointer',
                border: 'none',
                background: active ? '#2559f6' : '#f1f5f9',
                color: active ? '#ffffff' : '#0f172a',
                fontSize: 12,
                fontWeight: active ? 750 : 600,
                transition: 'all 0.16s ease',
              }}
            >
              {item.label}
            </button>
          );
        })}
      </div>

      <div
        style={{
          marginTop: 14,
          textAlign: 'center',
          fontSize: 12.5,
          color: '#475569',
          lineHeight: 1.55,
          minHeight: 40,
        }}
      >
        <span
          style={{
            display: 'inline-block',
            fontSize: 10.5,
            fontFamily: 'var(--mono)',
            fontWeight: 700,
            color: '#2559f6',
            marginRight: 6,
          }}
        >
          [{activeKey.sub}]
        </span>
        <span>{isEn ? activeKey.detailEn : activeKey.detailZh}</span>
      </div>
    </div>
  );
};
