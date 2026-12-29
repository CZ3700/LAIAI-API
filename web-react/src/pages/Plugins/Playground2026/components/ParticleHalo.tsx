import React, { useEffect, useRef } from 'react';

interface ParticleHaloProps {
  isLight: boolean;
}

const ParticleHalo: React.FC<ParticleHaloProps> = ({ isLight }) => {
  const canvasRef = useRef<HTMLCanvasElement>(null);

  useEffect(() => {
    const canvas = canvasRef.current;
    if (!canvas) return;
    const ctx = canvas.getContext('2d');
    if (!ctx) return;

    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    let raf = 0;
    let w = 0;
    let h = 0;

    const resize = () => {
      const parent = canvas.parentElement;
      if (!parent) return;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      w = parent.clientWidth;
      h = parent.clientHeight;
      canvas.width = Math.max(1, Math.floor(w * dpr));
      canvas.height = Math.max(1, Math.floor(h * dpr));
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };
    resize();
    window.addEventListener('resize', resize, { passive: true });

    const count = 90;
    const particles = Array.from({ length: count }, (_, i) => {
      const angle = (i / count) * Math.PI * 2 + Math.random() * 0.4;
      const radius = 140 + Math.random() * 290;
      return {
        angle,
        radius,
        speed: (Math.random() * 0.0007 + 0.00025) * (i % 2 === 0 ? 1 : -1),
        size: Math.random() * 1.9 + 0.7,
        alpha: Math.random() * 0.55 + 0.15,
      };
    });

    const render = () => {
      ctx.clearRect(0, 0, w, h);
      const cx = w / 2;
      const cy = h * 0.46;

      // Soft central halo
      const grad = ctx.createRadialGradient(cx, cy, 40, cx, cy, 380);
      if (isLight) {
        grad.addColorStop(0, 'rgba(59, 130, 246, 0.12)');
        grad.addColorStop(0.6, 'rgba(99, 102, 241, 0.05)');
        grad.addColorStop(1, 'rgba(255, 255, 255, 0)');
      } else {
        grad.addColorStop(0, 'rgba(59, 130, 246, 0.14)');
        grad.addColorStop(0.55, 'rgba(139, 92, 246, 0.05)');
        grad.addColorStop(1, 'rgba(10, 10, 11, 0)');
      }
      ctx.fillStyle = grad;
      ctx.fillRect(0, 0, w, h);

      for (const p of particles) {
        if (!reduced) p.angle += p.speed;
        const x = cx + Math.cos(p.angle) * p.radius * (w < 600 ? 0.65 : 1);
        const y = cy + Math.sin(p.angle) * p.radius * 0.55;
        ctx.beginPath();
        ctx.arc(x, y, p.size, 0, Math.PI * 2);
        ctx.fillStyle = isLight
          ? `rgba(59, 130, 246, ${p.alpha * 0.75})`
          : `rgba(226, 232, 240, ${p.alpha})`;
        ctx.fill();
      }
      if (!reduced) {
        raf = requestAnimationFrame(render);
      }
    };
    render();

    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener('resize', resize);
    };
  }, [isLight]);

  return (
    <canvas
      ref={canvasRef}
      style={{
        position: 'absolute',
        inset: 0,
        width: '100%',
        height: '100%',
        pointerEvents: 'none',
        zIndex: 1,
      }}
    />
  );
};

export default ParticleHalo;
