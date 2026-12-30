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

export const ComposerHorizonHalo: React.FC<{ isLight: boolean }> = ({ isLight }) => {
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
    let phase = 0;

    const resize = () => {
      const parent = canvas.parentElement;
      if (!parent) return;
      const dpr = Math.min(window.devicePixelRatio || 1, 2);
      w = parent.clientWidth + 12;
      h = 180;
      canvas.width = Math.max(1, Math.floor(w * dpr));
      canvas.height = Math.max(1, Math.floor(h * dpr));
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    };
    resize();
    window.addEventListener('resize', resize, { passive: true });

    const sparks = Array.from({ length: 42 }, (_, i) => ({
      t: i / 42,
      offsetY: Math.random() * 28 + 4,
      speed: 0.0005 + Math.random() * 0.0008,
      size: Math.random() * 1.6 + 0.6,
      alpha: Math.random() * 0.55 + 0.2,
    }));

    const render = () => {
      ctx.clearRect(0, 0, w, h);
      const baseY = 56;
      const cx = w / 2;

      // Curved luminous horizon glow resting just above composer top edge
      const glow = ctx.createRadialGradient(cx, baseY + 14, 18, cx, baseY + 18, w * 0.48);
      if (isLight) {
        glow.addColorStop(0, 'rgba(37, 99, 235, 0.22)');
        glow.addColorStop(0.42, 'rgba(99, 102, 241, 0.10)');
        glow.addColorStop(1, 'rgba(255, 255, 255, 0)');
      } else {
        glow.addColorStop(0, 'rgba(66, 118, 255, 0.34)');
        glow.addColorStop(0.38, 'rgba(139, 92, 246, 0.14)');
        glow.addColorStop(0.7, 'rgba(15, 15, 15, 0)');
        glow.addColorStop(1, 'rgba(15, 15, 15, 0)');
      }
      ctx.fillStyle = glow;
      ctx.fillRect(0, 0, w, h);

      // Soft horizon wave arc
      ctx.save();
      ctx.beginPath();
      const steps = 48;
      for (let i = 0; i <= steps; i++) {
        const u = i / steps;
        const x = 18 + u * (w - 36);
        const env = Math.sin(u * Math.PI);
        const wave = Math.sin(u * Math.PI * 2 + phase) * 3.5 * env;
        const y = baseY - env * 12 + wave;
        if (i === 0) ctx.moveTo(x, y);
        else ctx.lineTo(x, y);
      }
      const lineGrad = ctx.createLinearGradient(18, 0, w - 18, 0);
      if (isLight) {
        lineGrad.addColorStop(0, 'rgba(59, 130, 246, 0)');
        lineGrad.addColorStop(0.35, 'rgba(59, 130, 246, 0.28)');
        lineGrad.addColorStop(0.5, 'rgba(99, 102, 241, 0.45)');
        lineGrad.addColorStop(0.65, 'rgba(59, 130, 246, 0.28)');
        lineGrad.addColorStop(1, 'rgba(59, 130, 246, 0)');
      } else {
        lineGrad.addColorStop(0, 'rgba(96, 165, 250, 0)');
        lineGrad.addColorStop(0.35, 'rgba(96, 165, 250, 0.45)');
        lineGrad.addColorStop(0.5, 'rgba(196, 181, 253, 0.72)');
        lineGrad.addColorStop(0.65, 'rgba(96, 165, 250, 0.45)');
        lineGrad.addColorStop(1, 'rgba(96, 165, 250, 0)');
      }
      ctx.strokeStyle = lineGrad;
      ctx.lineWidth = 1.5;
      ctx.stroke();
      ctx.restore();

      // Floating micro-sparks along the arc
      for (const s of sparks) {
        if (!reduced) s.t = (s.t + s.speed) % 1;
        const env = Math.sin(s.t * Math.PI);
        const x = 24 + s.t * (w - 48);
        const y = baseY - env * 12 - s.offsetY * (0.35 + env * 0.65) + Math.sin(phase * 1.4 + s.t * 12) * 3;
        ctx.beginPath();
        ctx.arc(x, y, s.size, 0, Math.PI * 2);
        ctx.fillStyle = isLight
          ? `rgba(59, 130, 246, ${s.alpha * env * 0.55})`
          : `rgba(224, 231, 255, ${s.alpha * env})`;
        ctx.fill();
      }

      if (!reduced) {
        phase += 0.012;
        raf = requestAnimationFrame(render);
      }
    };
    render();

    return () => {
      cancelAnimationFrame(raf);
      window.removeEventListener('resize', resize);
    };
  }, [isLight]);

  return <canvas ref={canvasRef} className="pg26-horizon-halo" aria-hidden="true" />;
};

export default ParticleHalo;
