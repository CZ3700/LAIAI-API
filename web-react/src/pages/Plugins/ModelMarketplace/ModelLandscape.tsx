import { useCallback } from 'react';
import { useThemeStore } from '../../../store/theme';
import { useInk } from '../../Portal/atlas/useInk';

// A print for each catalogue entry. Draw once per change of model, size or theme.
export default function ModelLandscape({ edition }: { edition: string }) {
  const { themeMode } = useThemeStore();
  const print = useCallback((ctx: CanvasRenderingContext2D, width: number, height: number) => {
    const styles = getComputedStyle(ctx.canvas);
    const ink = styles.getPropertyValue('--ui-ink').trim();
    const paper = styles.backgroundColor;
    let seed = 19;
    for (const c of edition) seed = (Math.imul(seed, 31) + c.charCodeAt(0)) >>> 0;
    const random = () => {
      seed = (Math.imul(seed, 1664525) + 1013904223) >>> 0;
      return seed / 4294967296;
    };
    const sun = width * (.55 + random() * .19);
    const horizon = height * (.40 + random() * .07);
    const radius = Math.min(width * .105, height * .235);
    const dot = (x: number, y: number, r: number) => {
      ctx.beginPath();
      ctx.arc(x, y, r, 0, Math.PI * 2);
      ctx.fill();
    };

    ctx.fillStyle = ink;
    ctx.globalAlpha = .15;
    for (let x = 0; x < width; x += 5) {
      for (let y = 0; y < height; y += 5) ctx.fillRect(x, y, .9, .9);
    }
    ctx.globalAlpha = 1;
    ctx.fillStyle = themeMode === 'dark' ? '#eb9263' : '#ca562d';
    dot(sun, horizon, radius);
    ctx.strokeStyle = ink;
    ctx.lineWidth = .7;
    for (let i = 0; i < 3; i++) {
      ctx.globalAlpha = .35;
      ctx.setLineDash(i === 1 ? [2, 4] : []);
      const orbit = radius * (1.28 + i * .51);
      ctx.beginPath();
      ctx.arc(sun, horizon, orbit, 0, Math.PI * 2);
      ctx.stroke();
      const a = (random() * .5 + .75) * Math.PI;
      ctx.globalAlpha = 1;
      dot(sun + orbit * Math.cos(a), horizon + orbit * Math.sin(a), 2.3);
    }
    ctx.setLineDash([]);

    // Midpoint displacement gives each ridge a silhouette. Repeated sloping
    // contours and areas of stipple keep the texture legible even at phone sizes.
    const steps = Math.min(2048, Math.max(8, 2 ** Math.ceil(Math.log2(width))));
    for (let layer = 0; layer < 5; layer++) {
      const profile = new Float32Array(steps + 1);
      const peak = layer % 2 === 0 ? .7 + random() * .25 : .22 + random() * .18;
      const h = .38 + layer * .13;
      for (let j = 0; j <= 8; j++) {
        const u = j / 8;
        profile[j * steps / 8] = h + .15 * random() - .27 * Math.exp(-((u-peak) ** 2) * 23)
          + .12 * Math.exp(-((u-sun/width) ** 2) * 44);
      }
      for (let span = steps / 8; span > 1; span /= 2) {
        for (let p = 0; p < steps; p += span) {
          profile[p + span / 2] = (profile[p] + profile[p + span]) / 2 +
            (random() - .5) * .55 * Math.pow(span / steps, .68);
        }
      }
      ctx.beginPath();
      ctx.moveTo(0, height);
      for (let p = 0; p <= steps; p++) ctx.lineTo(p * width / steps, profile[p] * height);
      ctx.lineTo(width, height);
      ctx.closePath();
      ctx.fillStyle = paper;
      ctx.fill();
      ctx.globalAlpha = .035 + layer * .044;
      ctx.fillStyle = ink;
      ctx.fill();
      ctx.globalAlpha = .38 + layer * .13;
      ctx.stroke();
      ctx.save();
      ctx.clip();
      ctx.lineWidth = .45 + .12 * layer;
      const stride = layer < 2 ? 2.1 : 1.65;
      const sign = peak < .5 ? 1 : -1;
      for (let x = 0; x < width; x += stride) {
        const p = Math.floor(x * steps / width);
        const y = profile[p] * height;
        const slope = height * (profile[Math.min(p + 6, steps)] - profile[p]);
        ctx.globalAlpha = (.15 + .82 * Math.min(1, Math.max(0, .43 + sign * slope * .104))) * (.42 + layer * .14);
        const run = height * (.12 + .58 * random());
        ctx.beginPath();
        ctx.moveTo(x, y);
        ctx.bezierCurveTo(x + sign * run * .21, y + run * .24, x + sign * run * .26, y + run * .44,
          x + sign * run, y + run);
        ctx.stroke();
        for (let j = 0; j < 10; j++) ctx.fillRect(x + random() * 2, y + random() * run, 1, 1);
      }
      ctx.restore();
      ctx.globalAlpha = 1;
    }
  }, [edition, themeMode]);
  const { canvas } = useInk(print, true);
  return <canvas className="mp-landscape" ref={canvas} aria-hidden="true" />;
}
