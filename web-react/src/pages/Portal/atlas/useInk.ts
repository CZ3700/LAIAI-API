import { useLayoutEffect, useRef } from 'react';

type Draw = (ctx: CanvasRenderingContext2D, width: number, height: number, time: number) => void;

// A resumed animation starts on its last sample. Time spent off screen,
// paused or in reduced-motion mode never counts as swimming time.
export function createInkLoop(paint: (elapsed: number) => void,
  scheduler: Pick<Window, 'requestAnimationFrame' | 'cancelAnimationFrame'> = window) {
  let active = false, moving = false;
  let frame: number | undefined, last: number | undefined;
  function refresh() {
    if (active && frame === undefined) frame = scheduler.requestAnimationFrame(tick);
  }
  function tick(now: number) {
    frame = undefined;
    if (!active) return;
    if (!moving) {
      paint(0);
      return;
    }
    const elapsed = last === undefined ? 0 : Math.min(64, now - last);
    if (last === undefined || elapsed >= 32) {
      last = now;
      paint(elapsed / 1000);
    }
    refresh();
  }
  function setActivity(visible: boolean, animate: boolean) {
    if (active === visible && moving === animate) return;
    active = visible;
    moving = animate;
    last = undefined;
    if (frame !== undefined) scheduler.cancelAnimationFrame(frame);
    frame = undefined;
    refresh();
  }
  return { refresh, setActivity };
}

// Pausing stops the clock, not the ability to redraw after resizing or dragging.
export function useInk(draw: Draw, paused: boolean) {
  const canvas = useRef<HTMLCanvasElement>(null);
  const time = useRef(0);
  const paint = useRef(draw);
  const refresh = useRef<() => void>(() => {});

  useLayoutEffect(() => {
    paint.current = draw;
    refresh.current();
  }, [draw]);

  useLayoutEffect(() => {
    const surface = canvas.current!;
    const ctx = surface.getContext('2d');
    if (!ctx) return;
    const reduced = matchMedia('(prefers-reduced-motion: reduce)');
    let visible = false;
    let width = 0, height = 0, scale = 1;

    function print() {
      if (!ctx || !width || !height || !visible || document.hidden) return;
      ctx.setTransform(scale, 0, 0, scale, 0, 0);
      ctx.clearRect(0, 0, width, height);
      ctx.save();
      paint.current(ctx, width, height, time.current);
      ctx.restore();
    }
    const loop = createInkLoop(elapsed => {
      time.current += elapsed;
      print();
    });
    function updateActivity() {
      loop.setActivity(visible && width > 0 && height > 0 && !document.hidden, !paused && !reduced.matches);
    }
    function resize() {
      width = surface.clientWidth;
      height = surface.clientHeight;
      updateActivity();
      if (!width || !height) return;
      scale = Math.min(2, window.devicePixelRatio || 1);
      // Setting either bitmap dimension erases the whole canvas. Never leave
      // the replacement image waiting for a future animation frame.
      const w = Math.round(width * scale), h = Math.round(height * scale);
      if (surface.width !== w) surface.width = w;
      if (surface.height !== h) surface.height = h;
      print();
    }
    refresh.current = loop.refresh;
    const size = new ResizeObserver(resize);
    const view = new IntersectionObserver(entries => {
      visible = entries[entries.length - 1].isIntersecting;
      updateActivity();
    });
    size.observe(surface);
    view.observe(surface);
    surface.addEventListener('contextrestored', print);
    reduced.addEventListener('change', updateActivity);
    document.addEventListener('visibilitychange', updateActivity);
    return () => {
      loop.setActivity(false, false);
      view.disconnect();
      size.disconnect();
      surface.removeEventListener('contextrestored', print);
      reduced.removeEventListener('change', updateActivity);
      document.removeEventListener('visibilitychange', updateActivity);
    };
  }, [paused]);
  return { canvas, refresh };
}
