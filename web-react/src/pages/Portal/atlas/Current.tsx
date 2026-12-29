import { useThemeStore } from '../../../store/theme';
import { useInk } from './useInk';

// The two streams of text carry the example request along the same contour as the ink.
export default function Current({ paused, request }: { paused: boolean; request: string }) {
  const dark = useThemeStore(s => s.themeMode === 'dark');
  const { canvas } = useInk((ctx, width, height, time) => {
    const ink = dark ? '#e8e5d9' : '#444a3d';
    const accent = dark ? '#ffa57b' : '#ad4529';
    const phase = time * .32;
    const slope = Math.min(10, width / 118 + 3) / width;
    const level = (x: number, strand: number) => {
      const angle = x * slope - phase;
      return height * (.5 + .17 * Math.sin(angle + strand * .93)
        + .10 * Math.cos(1.56 * angle + phase * .21 - strand) + .12 * strand);
    };
    ctx.lineWidth = .75;
    ctx.font = '9px Menlo, monospace';
    for (let i = -10; i <= 10; i++) {
      const strand = i / 10;
      if (i === -5 || i === 5) {
        ctx.fillStyle = i < 0 ? accent : ink;
        ctx.globalAlpha = .54;
        const slide = time * (i < 0 ? 22 : 16);
        for (let n = -1; n <= width / 8; n++) {
          const x = n * 8 + slide % 8;
          const index = (n - Math.floor(slide / 8)) % request.length;
          ctx.fillText(request.at(index)!, x, level(x, strand) + 3);
        }
        continue;
      }
      ctx.strokeStyle = i === 0 ? accent : ink;
      ctx.globalAlpha = i === 0 ? .55 : .2 - .13 * Math.abs(strand);
      ctx.beginPath();
      for (let x = 0; x <= width + 4; x += 4) ctx.lineTo(x, level(x, strand));
      ctx.stroke();
    }
    for (let n = 0; n < 3; n++) {
      const x = ((time * 42 + (n + .2) * width / 3) % (width + 8)) - 4;
      ctx.globalAlpha = .95;
      ctx.fillStyle = accent;
      ctx.beginPath();
      ctx.arc(x, level(x, 0), 2.5, 0, 2 * Math.PI);
      ctx.fill();
    }
  }, paused);
  return <canvas className="relay-current" aria-hidden ref={canvas}/>;
}
